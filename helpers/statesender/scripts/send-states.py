#!/usr/bin/env python3
"""Sends the states read from standard input to mitstack: each change, a sign of life while nothing changes, and now and then a complete list.

Usage: send-states.py --origin URL --token-file FILE --key-file FILE --kid ID --sign SIGN_SH --time-file FILE
Each input line is a JSON list of the state of every resource, as {"subscription", "resource", "state", "reason", "judgedAgainst"}.
It exists so a host that runs no Go sends what the Go form of the state sender sends. End its input when the states can no longer be read, since its signs of life say they still hold.
"""
import argparse
import datetime
import email.utils
import json
import os
import queue
import random as randomness
import re
import subprocess
import sys
import tempfile
import threading
import time
import unicodedata
import urllib.error
import urllib.parse
import urllib.request

# Filled in by the kit from the limits of the Go form.
LIMITS = {}

ROUTE = "/v1/state-messages"
PROOF_HEADER = "Mitstack-Report-Proof"
SENT_AT_AHEAD = "sent_at_ahead"
NO_REASON = "no reason was given"
STATES = ("ok", "degraded", "down", "changing")
FIELDS = ("subscription", "resource", "state", "reason", "judgedAgainst")
# RETRY_SPREAD is the share of a wait that random moves.
RETRY_SPREAD = 5
SHORTEST_SECRET = 4
REDACTED = "[REDACTED]"
READ_CHUNK = 1 << 16
SECOND = 1000000
EPOCH = datetime.datetime(1970, 1, 1, tzinfo=datetime.timezone.utc)
EXIT_BAD_INPUT = 2


class Unanswered(Exception):
    """mitstack may have the request, and gave no answer to it."""


class Unsent(Exception):
    """The request never left the host."""


class BadInput(Exception):
    """The input holds no states the sender can read."""


def log(text):
    print("state-sender: " + text, file=sys.stderr, flush=True)


def is_control(char):
    return unicodedata.category(char) == "Cc"


def is_text(text, longest):
    return len(text) <= longest and not any(is_control(c) or "\ud800" <= c <= "\udfff" for c in text)


def one_line(text, longest):
    """Returns text as mitstack takes it: no control character or lone surrogate, trimmed, and cut to longest characters."""
    text = "".join(" " if is_control(c) else "\ufffd" if "\ud800" <= c <= "\udfff" else c for c in text).strip()
    return text if len(text) <= longest else text[: longest - 1] + "…"


def without(text, secrets):
    for secret in sorted(secrets, key=len, reverse=True):
        if len(secret) >= SHORTEST_SECRET:
            text = text.replace(secret, REDACTED)
    return text


def scrub(text, secrets):
    return one_line(without(text, secrets), LIMITS["maxLogChars"])


def at_most(lines):
    most = LIMITS["maxLogLines"]
    if len(lines) <= most:
        return lines
    return lines[:most] + ["%d more lines like these are left out" % (len(lines) - most)]


def encoded(value):
    """Returns value as the compact JSON the Go form writes, which escapes the two Unicode line separators."""
    text = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
    return text.replace("\u2028", "\\u2028").replace("\u2029", "\\u2029").encode()


def stamp(micros):
    """Returns microseconds since 1970 as an RFC 3339 time without trailing zeros."""
    at = EPOCH + datetime.timedelta(microseconds=micros)
    text = at.strftime("%Y-%m-%dT%H:%M:%S").rjust(19, "0")
    return text + (".%06d" % at.microsecond).rstrip("0").rstrip(".") + "Z"


def parse_stamp(text):
    found = re.fullmatch(r"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)(?:\.(\d{1,6}))?Z", text)
    if not found:
        raise ValueError("%r is no time" % text)
    at = datetime.datetime.strptime(found.group(1) + "+0000", "%Y-%m-%dT%H:%M:%S%z")
    return (at - EPOCH) // datetime.timedelta(microseconds=1) + int((found.group(2) or "").ljust(6, "0"))


def retry_after_seconds(value, now):
    """Returns the wait a Retry-After of seconds or of an HTTP date asks for, at most the longest one honoured, and 0 for one that asks for none."""
    value, longest = (value or "").strip(), LIMITS["longestRetryAfterSeconds"]
    if re.fullmatch(r"[0-9]+", value):
        # Python refuses to convert more than 4300 digits.
        return min(int(value), longest) if len(value) <= 18 else longest
    try:
        at = email.utils.parsedate_to_datetime(value)
        if at.tzinfo is None:
            at = at.replace(tzinfo=datetime.timezone.utc)
        return min(max(at.timestamp() - now, 0), longest)
    except (TypeError, ValueError, OverflowError, OSError, IndexError):
        return 0


class Times:
    """The times a sender does not go back behind, in microseconds: accepted is the newest of a request mitstack took, counts the
    newest mitstack may have stored, so also one it answered with a 5xx or not at all, and issued the newest given out."""

    def __init__(self, path):
        self.path = path
        self.said = ""
        self.accepted = self.counts = 0
        try:
            with open(path, encoding="utf-8") as f:
                kept = json.load(f)
            self.accepted, self.counts = (parse_stamp(kept[name]) if kept.get(name) else 0 for name in ("accepted", "counts"))
        except FileNotFoundError:
            pass
        except (ValueError, TypeError, AttributeError) as e:
            raise ValueError("the time file %s holds no times" % path) from e
        self.issued = self.counts

    def next(self, wall):
        self.issued = max(wall, self.issued + 1)
        return self.issued

    def keep(self):
        """Writes the time file, and logs a failure once until it changes, since the states still go out."""
        kept = {name: stamp(at) for name, at in (("accepted", self.accepted), ("counts", self.counts)) if at}
        said = ""
        try:
            fd = os.open(self.path + ".tmp", os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, "wb") as f:
                f.write(encoded(kept))
            os.replace(self.path + ".tmp", self.path)
        except OSError as e:
            said = "the newest time sent could not be kept (%s)" % one_line(str(e), LIMITS["maxLogChars"])
        if said and said != self.said:
            log(said)
        self.said = said


class Request:
    def __init__(self, sent_at, counted_before):
        self.sent_at = sent_at
        self.counted_before = counted_before
        self.body = b""
        self.messages = []
        self.left = []


class Sender:
    """Decides what the next request holds and when it is due, as the ledger of the Go form does, and sends it."""

    def __init__(self, call, time_file, wall, mono, random):
        self.call, self.wall, self.mono, self.random = call, wall, mono, random
        self.times = Times(time_file)
        self.known = False
        self.current = {}
        self.pending = []
        self.need_list = True
        self.not_before = self.quiet_until = self.list_at = float("-inf")
        self.failures = 0
        self.said_of_states = set()
        self.said_refused = {}
        self.said_no_fit = False

    def run(self, inbox):
        """Sends until inbox raises, which it does once no states come any more."""
        while True:
            wait = self.wait()
            if wait is not None and wait <= 0:
                self.send()
                wait = 0
            got = inbox(wait)
            if got is not None:
                self.take(*got)

    def wait(self):
        if not self.known:
            return None
        due = self.not_before
        if not self.need_list and not self.pending:
            due = max(due, min(self.list_at, self.quiet_until))
        return due - self.mono()

    def take(self, states, wall):
        kept, lines = clean(states)
        changed = []
        for key, state in kept.items():
            before = self.current.get(key)
            if before and all(before[name] == state[name] for name in FIELDS):
                kept[key] = before
            else:
                changed.append(state)
        if changed:
            at = self.times.next(wall)
            for state in changed:
                state["at"] = at
        self.current, self.known = kept, True
        self.said_refused = {key: reason for key, reason in self.said_refused.items() if key in kept}
        if not self.need_list:
            self.pending += in_order(changed)
        fresh = [line for line in dict.fromkeys(lines) if line not in self.said_of_states]
        self.said_of_states = set(lines)
        for line in at_most(fresh):
            log(line)

    def request(self):
        """Makes the next request, a complete list when one is due and it fits."""
        req = Request(self.times.next(self.wall()), self.times.counts)
        self.times.counts = req.sent_at
        now = self.mono()
        whole = self.need_list or now >= self.list_at
        if whole:
            for state in self.current.values():
                state["at"] = min(state["at"], req.sent_at)
            self.pending = in_order(self.current.values())
        texts = self.fitting(envelope(req.sent_at, False))
        fits = len(texts) == len(self.pending)
        if whole:
            if not fits and not self.said_no_fit:
                log("the states of all resources do not fit one request, so they go in several and mitstack gets no complete list")
            self.said_no_fit = not fits
            self.need_list, self.list_at = False, now + LIMITS["listSeconds"]
        req.messages, req.left = self.pending[: len(texts)], self.pending[len(texts):]
        req.body = envelope(req.sent_at, whole and fits)[:-2] + b",".join(texts) + b"]}"
        self.pending = []
        return req

    def fitting(self, head):
        size, texts = len(head), []
        for state in self.pending:
            text = encoded(message(state))
            size += len(text) + 1
            if texts and (len(texts) == LIMITS["maxMessages"] or size > LIMITS["maxBodyBytes"]):
                break
            texts.append(text)
        return texts

    def send(self):
        req = self.request()
        self.times.keep()
        status, asked, ahead, unsent = 0, 0, False, False
        try:
            status, retry_after, raw = self.call(req.body)
            refused = read_refused(raw) if status == 200 else None
            if refused is not None:
                self.accepted(req, refused)
                return
            if status == 200:
                status, problem = 0, "mitstack answered 200 with a body that is not its own"
            else:
                asked = retry_after_seconds(retry_after, self.wall() / SECOND)
                text, code = read_error(raw)
                ahead = status == 400 and code == SENT_AT_AHEAD
                problem = "mitstack answered %d" % status + (" (%s)" % text if text else "")
        except Unanswered as e:
            problem = "mitstack gave no answer (%s)" % e
        except Unsent as e:
            unsent, problem = True, str(e)
        self.failed(req, problem, asked, ahead, unsent or 400 <= status < 500)

    def accepted(self, req, refused):
        if self.failures:
            log("mitstack takes the states again, failed sends before this one: %d" % self.failures)
        self.failures = 0
        self.times.accepted = req.sent_at
        self.times.keep()
        self.pending = req.left + self.pending
        self.not_before = self.mono() + LIMITS["sendGapSeconds"]
        self.quiet_until = self.mono() + LIMITS["signOfLifeSeconds"]
        for line in at_most(self.refusals(req.messages, refused)):
            log(line)

    def refusals(self, messages, refused):
        """Returns a line for each refused message whose resource was not refused for that reason already."""
        reasons, lines = {}, []
        for index, reason in refused:
            if not 0 <= index < len(messages):
                lines.append("mitstack refused a message %d, which this request does not hold" % index)
                continue
            key = key_of(messages[index])
            reasons[key] = reason
            if self.said_refused.get(key) != reason:
                lines.append("mitstack refused %s/%s (%s)" % (key + (reason,)))
        for state in messages:
            self.said_refused.pop(key_of(state), None)
        self.said_refused.update(reasons)
        return lines

    def failed(self, req, problem, asked, ahead, stored_nothing):
        self.failures += 1
        if ahead:
            self.times.counts = self.times.accepted
        elif stored_nothing:
            self.times.counts = req.counted_before
        if stored_nothing:
            self.times.issued = self.times.counts
        self.times.keep()
        self.pending, self.need_list = [], True
        # The exponent is bounded, since a wait of a sender that fails for months would overflow.
        wait = min(LIMITS["firstRetrySeconds"] * 2 ** min(self.failures - 1, 16), LIMITS["longestRetrySeconds"])
        part = self.random() / RETRY_SPREAD
        wait = max(wait - part * wait, asked + part * asked)
        self.not_before = self.mono() + wait
        log("%s, so all states go again in %d seconds" % (problem, int(wait + 0.5)))


def key_of(state):
    return (state["subscription"], state["resource"])


def in_order(states):
    return sorted(states, key=key_of)


def message(state):
    """Returns the state as mitstack reads it, without the fields that say nothing."""
    sent = {"subscription": state["subscription"], "resource": state["resource"], "state": state["state"],
            "reason": state["reason"], "at": stamp(state["at"]), "judgedAgainst": state["judgedAgainst"]}
    return {name: value for name, value in sent.items() if value or name not in ("reason", "judgedAgainst")}


def envelope(sent_at, complete):
    return encoded({"sentAt": stamp(sent_at), "nextBy": stamp(sent_at + LIMITS["nextBySeconds"] * SECOND),
                    "complete": complete, "messages": []})


def clean(states):
    """Returns the states as mitstack takes them, keyed by resource, and lines that say what was changed or left out."""
    kept, lines = {}, []
    for given in states:
        state = {name: given.get(name) or "" for name in FIELDS}
        key = key_of(state)
        if not all(name and is_text(name, LIMITS["maxNameChars"]) for name in key):
            lines.append("an entry is left out, since its subscription or its resource is no name of 1 to %d characters" % LIMITS["maxNameChars"])
            continue
        if state["state"] not in STATES:
            lines.append("%s/%s is left out, since its state is none of ok, degraded, down and changing" % key)
            continue
        state["reason"] = one_line(state["reason"], LIMITS["maxTextChars"])
        if not state["reason"] and state["state"] != "ok":
            state["reason"] = NO_REASON
            lines.append('%s/%s is %s without a reason, so mitstack gets "%s"' % (key + (state["state"], NO_REASON)))
        if not is_text(state["judgedAgainst"], LIMITS["maxTextChars"]):
            state["judgedAgainst"] = ""
            lines.append("%s/%s is sent without what it was judged against, since that is over %d characters or holds a control character"
                         % (key + (LIMITS["maxTextChars"],)))
        if key in kept:
            lines.append("%s/%s is listed twice, and its last entry counts" % key)
        kept[key] = state
    return kept, lines


def read_json(raw):
    try:
        return json.loads(raw)
    # The parser raises RecursionError, not ValueError, on nesting deeper than its stack holds.
    except (ValueError, RecursionError):
        return None


def read_error(raw):
    said = read_json(raw)
    if not isinstance(said, dict) or not isinstance(said.get("error", ""), str):
        return "", None
    return one_line(said.get("error", ""), LIMITS["maxLogChars"]), said.get("code")


def read_refused(raw):
    """Returns the refused messages of mitstack's answer as pairs of index and reason, or None for a body that is not its own."""
    said = read_json(raw)
    refused = said.get("refused") if isinstance(said, dict) else None
    if not isinstance(refused, list):
        return None
    pairs = [(r.get("index"), r.get("reason")) if isinstance(r, dict) else (None, None) for r in refused]
    if not all(type(index) is int and isinstance(reason, str) for index, reason in pairs):
        return None
    return [(index, one_line(reason, LIMITS["maxLogChars"])) for index, reason in pairs]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Keeps the token from following a redirect to another host; a redirect answers as the HTTP error it is."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


# An empty ProxyHandler sends the token straight to mitstack, never through a proxy the environment names.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect)


class Caller:
    """Signs each body, posts it, and keeps the token, the proof and the body out of what it returns and raises."""

    def __init__(self, args):
        self.args = args

    def __call__(self, body):
        try:
            with open(self.args.token_file, encoding="utf-8") as f:
                token = f.read().strip()
        except (OSError, ValueError) as e:
            raise Unsent("the report token could not be read (%s)" % (getattr(e, "strerror", None) or type(e).__name__)) from None
        # An HTTP library's error for a token it cannot send repeats the token in a form no search for it finds.
        if not re.fullmatch(r"[!-~]+", token):
            raise Unsent("the report token could not be read (its file holds no token)")
        proof = self.prove(body, token)
        secrets = [token, proof, body.decode()]
        req = urllib.request.Request(self.args.origin + ROUTE, data=body, method="POST")
        for name, value in (("Authorization", "Bearer " + token), ("Content-Type", "application/json"), (PROOF_HEADER, proof)):
            req.add_header(name, value)
        deadline = time.monotonic() + LIMITS["callTimeoutSeconds"]
        try:
            with OPENER.open(req, timeout=LIMITS["callTimeoutSeconds"]) as resp:
                return resp.status, None, scrubbed(read_answer(resp, deadline), secrets)
        except urllib.error.HTTPError as e:
            return e.code, e.headers.get("Retry-After"), scrubbed(read_refusal(e, deadline), secrets)
        # The TLS, HTTP and socket libraries name no closed set of errors, so any is a request without an answer.
        except Exception as e:
            raise Unanswered(scrub(str(getattr(e, "reason", None) or e) or type(e).__name__, secrets)) from None

    def prove(self, body, token):
        try:
            with tempfile.NamedTemporaryFile() as f:
                f.write(body)
                f.flush()
                cmd = [self.args.sign, "proof", self.args.key_file, self.args.kid, self.args.origin, f.name, str(int(time.time()))]
                proof = subprocess.run(cmd, check=True, capture_output=True, text=True, stdin=subprocess.DEVNULL,
                                       timeout=LIMITS["callTimeoutSeconds"]).stdout.strip()
        except subprocess.CalledProcessError as e:
            raise Unsent("the request could not be signed (%s)" % scrub(e.stderr or "exit %d" % e.returncode, [token, body.decode()])) from None
        except subprocess.TimeoutExpired:
            raise Unsent("the request could not be signed (the signer did not end in time)") from None
        except (OSError, ValueError) as e:
            raise Unsent("the request could not be signed (%s)" % scrub(str(e), [token, body.decode()])) from None
        if not re.fullmatch(r"[!-~]+", proof):
            raise Unsent("the request could not be signed (the signer gave no proof)")
        return proof


def read_answer(resp, deadline):
    """Returns up to one byte past the longest answer, and gives up at the deadline however slowly the rest comes."""
    raw = b""
    while len(raw) <= LIMITS["maxAnswerBytes"]:
        chunk = resp.read1(READ_CHUNK)
        if not chunk:
            break
        raw += chunk
        if time.monotonic() > deadline:
            raise TimeoutError("the answer did not end in time")
    return raw


def read_refusal(error, deadline):
    try:
        return read_answer(error, deadline)
    # The status already says what happened, whatever ends the reading of its text.
    except Exception:
        return b""


def scrubbed(raw, secrets):
    """Returns a JSON answer without the secrets, which it can only be searched for once its strings are decoded."""
    def clear(value):
        if isinstance(value, str):
            return without(value, secrets)
        if isinstance(value, list):
            return [clear(v) for v in value]
        if isinstance(value, dict):
            return {key: clear(v) for key, v in value.items()}
        return value
    try:
        return json.dumps(clear(json.loads(raw))).encode()
    except (ValueError, RecursionError):
        return b""


def is_states(value):
    return isinstance(value, list) and all(
        isinstance(entry, dict) and all(isinstance(entry.get(name, ""), str) for name in FIELDS) for entry in value)


def read_input(lines, inbox):
    """Puts each input line on inbox with the time it arrived, then the exception that ends the sender."""
    try:
        for line in lines:
            states = read_json(line)
            if not is_states(states):
                raise BadInput("a line of the input is no JSON list of states")
            inbox.put((states, time.time_ns() // 1000))
        inbox.put(EOFError())
    except BadInput as e:
        inbox.put(e)
    # Whatever ends the reading ends the sender, or its signs of life would go on for states nobody reads.
    except Exception as e:
        inbox.put(BadInput("the input could not be read (%s)" % type(e).__name__))


def next_input(inbox):
    def take(wait):
        try:
            got = inbox.get(timeout=wait)
        except queue.Empty:
            return None
        if isinstance(got, Exception):
            raise got
        return got
    return take


def parse_args(argv):
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    for name in ("--origin", "--token-file", "--key-file", "--kid", "--sign", "--time-file"):
        parser.add_argument(name, required=True)
    args = parser.parse_args(argv)
    at = urllib.parse.urlsplit(args.origin)
    if not at.netloc or "@" in at.netloc or args.origin != "https://" + at.netloc:
        parser.error("--origin is not an https origin such as https://api.example.com")
    return args


def main(argv):
    args = parse_args(argv)
    try:
        sender = Sender(call=Caller(args), time_file=args.time_file, wall=lambda: time.time_ns() // 1000, mono=time.monotonic,
                        random=randomness.random)
    except (OSError, ValueError) as e:
        log("the time file cannot be used, so the sender stops: %s" % e)
        return 1
    inbox = queue.Queue()
    threading.Thread(target=read_input, args=(sys.stdin.buffer, inbox), daemon=True).start()
    try:
        sender.run(next_input(inbox))
    except EOFError:
        return 0
    except BadInput as e:
        log("%s, so the sender stops" % e)
        return EXIT_BAD_INPUT


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
