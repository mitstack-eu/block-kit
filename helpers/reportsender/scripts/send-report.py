#!/usr/bin/env python3
"""Enrols this server with mitstack once, then posts its signed report, run by a systemd timer.

Usage: send-report.py CONFIG_FILE, as the rendered service unit runs it.
It exists so a server that runs no Kubernetes proves it is ready by a report it signs itself, with nobody logging in to it.
"""
import email.utils
import json
import os
import re
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

# A test runs the sender under a scratch root; on a server the variable is unset and every path is the server's own.
ROOT = os.environ.get("REPORT_SENDER_ROOT", "")
# The platform answers a node within 20 seconds.
TIMEOUT = 20
FALLBACK_WAIT = 30
LONGEST_WAIT = 300
CHECK_TIMEOUT = 60
CHECK_OUTPUT_LIMIT = 64 << 10
REPORT_TOKEN_RE = re.compile(r"^[0-9a-f]{64}$")
STOPPED = "enrolment-stopped"
REPORT_CONTRACT = "node-report/v1"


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


OPENER = urllib.request.build_opener(NoRedirect)


def post(config, route, bearer, body, headers=()):
    req = urllib.request.Request(config["origin"] + route, data=body, method="POST")
    req.add_header("Authorization", "Bearer " + bearer)
    req.add_header("Content-Type", "application/json")
    for name, value in headers:
        req.add_header(name, value)
    with OPENER.open(req, timeout=TIMEOUT) as resp:
        return resp.read()


def retry_after(value):
    try:
        return min(max(0, int(value)), LONGEST_WAIT)
    except (TypeError, ValueError):
        pass
    try:
        return min(max(0, int(email.utils.parsedate_to_datetime(value).timestamp() - time.time())), LONGEST_WAIT)
    except (TypeError, ValueError):
        return FALLBACK_WAIT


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


def wait_after(config, err):
    """Returns the seconds to wait before enrolling again, or None when no retry changes the answer."""
    code = err.code
    if code == 401:
        wait = config["refusedRetrySeconds"]
        log("enrol: the platform answered 401, so it does not admit this server yet; asking again in %ds" % wait)
        return wait
    if code == 429 or code >= 500:
        wait = retry_after(err.headers.get("Retry-After"))
        log("enrol: the platform answered %d; asking again in %ds" % (code, wait))
        return wait
    return None


def stop_enrolling(config, code):
    line = "enrol: the platform answered %d, which no retry changes, so the sender stops for good" % code
    write_secret(os.path.join(on_server(config["stateDir"]), STOPPED), line + "\n")
    log(line)


def spend(config, token):
    """Returns the platform's answer to the enrolment, or None once the sender stops for good."""
    body = json.dumps({"subscriptionId": config["subscriptionId"]}).encode()
    while True:
        try:
            return json.loads(post(config, "/v1/cluster-enrolments", token, body))
        except urllib.error.HTTPError as e:
            wait = wait_after(config, e)
            if wait is None:
                stop_enrolling(config, e.code)
                return None
        except (urllib.error.URLError, OSError, ValueError) as e:
            wait = FALLBACK_WAIT
            log("enrol: the platform was not reached or its answer not read (%s); asking again in %ds" % (e, wait))
        time.sleep(wait)


def enrolled(config):
    report_token = on_server(config["reportTokenFile"])
    if os.path.exists(report_token):
        return True
    stopped = read_text(os.path.join(on_server(config["stateDir"]), STOPPED))
    if stopped:
        log(stopped)
        return False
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
        log("enrol: the platform's answer holds no report token of 64 lowercase hex characters")
        return False
    write_secret(report_token, kept + "\n")
    os.remove(token_file)
    log("enrol: the enrolment token is spent and removed, and the server holds its report token")
    return True


def unreadable(reason):
    return {"unreadable": reason}


def readiness_state(config):
    try:
        done = subprocess.run([on_server(config["readinessCheck"])], capture_output=True, timeout=CHECK_TIMEOUT)
    except subprocess.TimeoutExpired:
        return unreadable("the readiness check ran past %d seconds" % CHECK_TIMEOUT)
    except OSError as e:
        return unreadable("the readiness check did not start: %s" % e.strerror)
    if done.returncode != 0:
        return unreadable("the readiness check exited %d" % done.returncode)
    try:
        state = json.loads(done.stdout[:CHECK_OUTPUT_LIMIT])
    except ValueError:
        return unreadable("the readiness check printed no JSON")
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
        return 1
    token = read_text(on_server(config["reportTokenFile"]))
    try:
        post(config, "/v1/cluster-reports", token, raw, [("Mitstack-Report-Proof", proof)])
    except urllib.error.HTTPError as e:
        log("report: the platform answered %d, so this report is lost and the timer sends the next" % e.code)
        return 1
    except (urllib.error.URLError, OSError) as e:
        log("report: the platform was not reached (%s), so the timer sends the next report" % e)
        return 1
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
        return 1
    if not enrolled(config):
        return 1
    return send_report(config)


if __name__ == "__main__":
    sys.exit(main(sys.argv))
