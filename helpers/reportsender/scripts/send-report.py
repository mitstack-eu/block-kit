#!/usr/bin/env python3
"""Enrols this server with mitstack once, then posts its signed report, run by a systemd timer.

Usage: send-report.py CONFIG_FILE, as the rendered service unit runs it.
It exists so a server that runs no Kubernetes proves it is ready by a report it signs itself, with nobody logging in to it.
"""
import calendar
import datetime
import email.utils
import json
import math
import os
import re
import select
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

# A test runs the sender under a scratch root; on a server the variable is unset and every path is the server's own.
ROOT = os.environ.get("REPORT_SENDER_ROOT", "")
CHECK_OUTPUT_LIMIT = 64 << 10
# mitstack's largest answer, an enrolment's four tokens, is a few hundred bytes; the bound leaves room for fields it adds.
ANSWER_LIMIT = 64 << 10
REPORT_TOKEN_RE = re.compile(r"^[0-9a-f]{64}$")
STOPPED = "enrolment-stopped"
NOT_BEFORE = "enrolment-not-before"
TIME_FORMAT = "%Y-%m-%dT%H:%M:%SZ"
REPORT_CONTRACT = "node-report/v1"
# EX_TEMPFAIL from sysexits.h: the enrolment met an answer time may change, and the timer's next run asks again.
EXIT_RETRY_ON_NEXT_RUN = 75
EXIT_FAILED = 1


class RetryOnNextRun(Exception):
    """The enrolment met an answer a later run may not meet, so this run ends and leaves it to the timer."""


class Unreadable(Exception):
    """The platform was not reached, or its answer could not be read."""


def log(line):
    print("report-sender: " + line, file=sys.stderr, flush=True)


def on_server(path):
    return ROOT + path


def read_text(path):
    try:
        with open(path) as f:
            return f.read().strip()
    except FileNotFoundError:
        return ""


def write_secret(path, text):
    tmp = path + ".tmp"
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    os.fchmod(fd, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(text)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Keeps a bearer from following a redirect to another host; a redirect answers as the HTTP error it is."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


# An empty ProxyHandler sends the bearer straight to the platform, never through a proxy the environment names.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect)


def post(config, route, bearer, body, headers=(), decode=bytes):
    """Returns the platform's answer, decoded; an HTTP error status raises as itself and any other failure as Unreadable."""
    req = urllib.request.Request(config["origin"] + route, data=body, method="POST")
    req.add_header("Authorization", "Bearer " + bearer)
    req.add_header("Content-Type", "application/json")
    for name, value in headers:
        req.add_header(name, value)
    timeout = config["callTimeoutSeconds"]
    try:
        with OPENER.open(req, timeout=timeout) as resp:
            raw = resp.read(ANSWER_LIMIT + 1)
        if len(raw) > ANSWER_LIMIT:
            raise ValueError("the answer is longer than %d bytes" % ANSWER_LIMIT)
        return decode(raw)
    except urllib.error.HTTPError:
        raise
    # Only the TLS, HTTP and JSON libraries and the bound run in this try; the libraries name no closed set of errors, so any is an answer not read.
    except Exception as e:
        raise Unreadable("%s: %.200r" % (type(e).__name__, str(e))) from e


def ensure_state_dir(config):
    state = on_server(config["stateDir"])
    os.makedirs(state, mode=0o700, exist_ok=True)
    os.chmod(state, 0o700)


def ensure_key(config):
    key = on_server(config["keyFile"])
    if os.path.exists(key):
        return
    tmp = key + ".tmp"
    old = os.umask(0o077)
    try:
        subprocess.run(["openssl", "genpkey", "-algorithm", "ed25519", "-out", tmp], check=True, capture_output=True)
    finally:
        os.umask(old)
    os.chmod(tmp, 0o600)
    os.replace(tmp, key)
    log("key: the server generated its own Ed25519 key")


def refusal_time_may_change(code):
    return code in (401, 429) or code >= 500


def why_refused(code):
    if code == 401:
        return "enrol: the platform answered 401, so it does not admit this server yet; the timer's next run asks again"
    return "enrol: the platform answered %d; the timer's next run asks again" % code


def stop_enrolling(config, code):
    line = "enrol: the platform answered %d, which no retry changes, so the sender stops for good" % code
    write_secret(os.path.join(on_server(config["stateDir"]), STOPPED), line + "\n")
    log(line)


def retry_after_seconds(value, now):
    """Returns the wait a Retry-After of seconds or of an HTTP date asks for, or None for a header that asks for none."""
    value = (value or "").strip()
    if re.fullmatch(r"[0-9]+", value):
        # Python refuses to convert more than 4300 digits, so leading zeros go first; a wait past 18 digits is past the cap anyway.
        digits = value.lstrip("0") or "0"
        wait = int(digits) if len(digits) <= 18 else math.inf
    else:
        try:
            at = email.utils.parsedate_to_datetime(value)
            if at.tzinfo is None:
                at = at.replace(tzinfo=datetime.timezone.utc)
            wait = at.timestamp() - now
        # A year too long for a C integer overflows inside the parser; any date a clock cannot hold asks for no wait.
        except (TypeError, ValueError, OverflowError, OSError):
            return None
    return wait if wait > 0 else None


def not_before_path(config):
    return os.path.join(on_server(config["stateDir"]), NOT_BEFORE)


def hold_calls(config, code, retry_after):
    """Records the time before which no run calls, capped at the longest wait, and returns the line that says so."""
    now = time.time()
    wait = retry_after_seconds(retry_after, now)
    if wait is None:
        return why_refused(code)
    held = time.strftime(TIME_FORMAT, time.gmtime(math.ceil(now + min(wait, config["longestRetryAfterSeconds"]))))
    write_secret(not_before_path(config), held + "\n")
    return "enrol: the platform answered %d and asked for a wait, so no run calls before %s; the first timer run after it asks again" % (code, held)


def wait_not_over(config):
    """Returns the recorded time before which no run calls while it is still ahead, at most the longest wait from now after a clock
    set back, and removes a time that has passed or cannot be read."""
    path = not_before_path(config)
    held = read_text(path)
    if not held:
        return None
    try:
        at = calendar.timegm(time.strptime(held, TIME_FORMAT))
    except ValueError:
        log("enrol: the recorded time before which no run calls is not a time, so this run ignores it")
        at = 0
    now = time.time()
    if at > now + config["longestRetryAfterSeconds"]:
        held = time.strftime(TIME_FORMAT, time.gmtime(math.ceil(now + config["longestRetryAfterSeconds"])))
        write_secret(path, held + "\n")
    if now < at:
        return held
    os.remove(path)
    return None


def spend(config, token):
    """Returns the platform's answer to this run's one enrolment, or None once the sender stops for good."""
    body = json.dumps({"subscriptionId": config["subscriptionId"]}).encode()
    try:
        return post(config, "/v1/cluster-enrolments", token, body, decode=json.loads)
    except urllib.error.HTTPError as e:
        if e.code in (429, 503):
            raise RetryOnNextRun(hold_calls(config, e.code, e.headers.get("Retry-After"))) from e
        if refusal_time_may_change(e.code):
            raise RetryOnNextRun(why_refused(e.code)) from e
        stop_enrolling(config, e.code)
        return None
    except Unreadable as e:
        raise RetryOnNextRun("enrol: the platform was not reached or its answer not read (%s); the timer's next run asks again" % e) from e


def enrolled(config):
    report_token = on_server(config["reportTokenFile"])
    if os.path.exists(report_token):
        return True
    stopped = read_text(os.path.join(on_server(config["stateDir"]), STOPPED))
    if stopped:
        log(stopped)
        return False
    held = wait_not_over(config)
    if held:
        raise RetryOnNextRun("enrol: the platform asked for no call before %s, so this run makes none; the first timer run after it asks again" % held)
    token_file = on_server(config["enrolmentTokenFile"])
    token = read_text(token_file)
    if not token:
        log("enrol: the server holds neither a report token nor an enrolment token, so it cannot enrol")
        return False
    answer = spend(config, token)
    if answer is None:
        return False
    kept = answer.get("reportToken") if isinstance(answer, dict) else None
    if not isinstance(kept, str) or not REPORT_TOKEN_RE.match(kept):
        raise RetryOnNextRun("enrol: the platform's answer holds no report token of 64 lowercase hex characters; the timer's next run asks again")
    write_secret(report_token, kept + "\n")
    os.remove(token_file)
    log("enrol: the enrolment token is spent and removed, and the server holds its report token")
    return True


def unreadable(reason):
    return {"unreadable": reason}


def seconds(n):
    return "1 second" if n == 1 else "%d seconds" % n


def end_group(proc):
    """Kills the check and every process it started, which share the session the check leads."""
    if proc.returncode is not None:
        return
    try:
        os.killpg(proc.pid, signal.SIGKILL)
    except ProcessLookupError:
        pass


def read_output(fd, deadline):
    """Reads up to one byte past the limit until the output closes, and returns what it read and whether the deadline came first."""
    out = b""
    while len(out) <= CHECK_OUTPUT_LIMIT:
        left = deadline - time.monotonic()
        if left <= 0 or not select.select([fd], [], [], left)[0]:
            return out, True
        chunk = os.read(fd, CHECK_OUTPUT_LIMIT + 1 - len(out))
        if not chunk:
            return out, False
        out += chunk
    return out, False


def run_check(path, timeout):
    """Returns the check's exit status, its output, and whether its output stayed open or the check ran past the timeout.

    The read ends at the deadline whoever holds the output, a process that left the check's session included.
    """
    proc = subprocess.Popen([path], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                            start_new_session=True)
    deadline = time.monotonic() + timeout
    try:
        out, timed_out = read_output(proc.stdout.fileno(), deadline)
        if not timed_out and len(out) <= CHECK_OUTPUT_LIMIT:
            try:
                proc.wait(timeout=max(deadline - time.monotonic(), 0))
            except subprocess.TimeoutExpired:
                timed_out = True
    finally:
        end_group(proc)
        proc.stdout.close()
    return proc.wait(), out, timed_out


def readiness_state(config):
    timeout = config["checkTimeoutSeconds"]
    try:
        status, out, timed_out = run_check(on_server(config["readinessCheck"]), timeout)
    except OSError as e:
        return unreadable("the readiness check did not start: %s" % e.strerror)
    if timed_out:
        return unreadable("the readiness check, or a process it started, held its output open past %s" % seconds(timeout))
    if len(out) > CHECK_OUTPUT_LIMIT:
        return unreadable("the readiness check printed more than %d bytes" % CHECK_OUTPUT_LIMIT)
    if status != 0:
        return unreadable("the readiness check exited %d" % status)
    try:
        state = json.loads(out)
    # The parser raises RecursionError, not ValueError, on nesting deeper than its stack holds.
    except (ValueError, RecursionError):
        return unreadable("the readiness check printed no JSON the sender could read")
    if not isinstance(state, dict):
        return unreadable("the readiness check printed JSON that is not an object")
    return state


def sign(config, mode, *rest):
    cmd = [on_server(config["sign"]), mode, on_server(config["keyFile"]), config["kid"], *rest]
    return subprocess.run(cmd, check=True, capture_output=True, text=True).stdout


def signed_report(config):
    """Returns the report's exact bytes and the proof that signs them."""
    made_at = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    report = {"checks": {"contract": REPORT_CONTRACT, "names": []}, "jwks": json.loads(sign(config, "keyset")),
              "madeAt": made_at, "state": readiness_state(config)}
    raw = json.dumps(report, separators=(",", ":"), sort_keys=True).encode()
    with tempfile.NamedTemporaryFile(dir=on_server(config["stateDir"])) as f:
        f.write(raw)
        f.flush()
        proof = sign(config, "proof", config["origin"], f.name, str(int(time.time())))
    return raw, proof


def send_report(config):
    try:
        raw, proof = signed_report(config)
    except subprocess.CalledProcessError as e:
        log("report: signing failed: %s" % (e.stderr or "").strip())
        return EXIT_FAILED
    token = read_text(on_server(config["reportTokenFile"]))
    try:
        post(config, "/v1/cluster-reports", token, raw, [("Mitstack-Report-Proof", proof)])
    except urllib.error.HTTPError as e:
        log("report: the platform answered %d, so this report is lost and the timer sends the next" % e.code)
        return EXIT_FAILED
    except Unreadable as e:
        log("report: the platform was not reached or its answer not read (%s), so the timer sends the next report" % e)
        return EXIT_FAILED
    log("report: the platform took the report")
    return 0


def main(argv):
    if len(argv) != 2:
        log("usage: send-report.py CONFIG_FILE")
        return 2
    try:
        with open(argv[1]) as f:
            config = json.load(f)
        ensure_state_dir(config)
        ensure_key(config)
    except (OSError, ValueError, subprocess.CalledProcessError) as e:
        log("the sender could not read its config or make its key: %s" % e)
        return EXIT_FAILED
    try:
        if not enrolled(config):
            return EXIT_FAILED
    except RetryOnNextRun as e:
        log(str(e))
        return EXIT_RETRY_ON_NEXT_RUN
    return send_report(config)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
