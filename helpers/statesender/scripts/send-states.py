#!/usr/bin/env python3
"""Sends the states read from standard input to mitstack: each change, a sign of life while nothing changes, and now and then a complete list.

Usage: send-states.py --origin URL --token-file FILE --key-file FILE --kid ID --sign SIGN_SH --time-file FILE [--old-key-file FILE --old-kid ID]
Each input line is a JSON list of the state of every resource, as {"subscription", "resource", "state", "reason", "judgedAgainst"},
or an object with at least one of these members, where one that is missing stays as the lines before gave it:
  states  that list, and nothing is sent before a line holds one
  facts   the list of every fact read on the host, as {"name", "value", "at"}, where "at" is when its reading began, such as
          2027-01-10T09:00:00Z, or missing for now; write it after every reading, also of values that did not change, since only
          that lets the sender say that they still hold
  keySet  the public key set of the host, which a set changed from the one mitstack holds needs the old key to prove, while its
          file is there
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
# random moves a wait by at most one part in RETRY_SPREAD.
RETRY_SPREAD = 5
SHORTEST_SECRET = 4
REDACTED = "[REDACTED]"
READ_CHUNK = 1 << 16
SECOND = 1000000
EPOCH = datetime.datetime(1970, 1, 1, tzinfo=datetime.timezone.utc)
EXIT_BAD_INPUT = 2
NULL = b"null"
# A reading is its time on the clock that is never set, and on the wall clock in microseconds. NEVER lies before every one.
NEVER = (float("-inf"), 0)


class Unanswered(Exception):
    """mitstack may have the request, and gave no answer to it."""


class Unsent(Exception):
    """The request never left the host."""


class Unsigned(Exception):
    """The signer gave no proof."""


class BadInput(Exception):
    """The input holds no states the sender can read."""


class BadTime(Exception):
    """A fact names no time its reading can have begun at."""


class Number:
    """A number of the input with the digits it was written with, which a Python number would not keep."""

    def __init__(self, text):
        self.text = text


def log(text):
    print("state-sender: " + text, file=sys.stderr, flush=True)


def is_control(char):
    return unicodedata.category(char) == "Cc"


def is_text(text, longest):
    return len(text) <= longest and not any(is_control(c) or "\ud800" <= c <= "\udfff" for c in text)


def without_surrogates(text):
    return re.sub("[\ud800-\udfff]", "\ufffd", text)


def one_line(text, longest):
    """Returns text as mitstack takes it: no control character or lone surrogate, trimmed, and cut to longest characters."""
    text = "".join(" " if is_control(c) else c for c in without_surrogates(text)).strip()
    return text if len(text) <= longest else text[: longest - 1] + "…"


def without(text, secrets):
    for secret in sorted(secrets, key=len, reverse=True):
        if len(secret) >= SHORTEST_SECRET:
            text = text.replace(secret, REDACTED)
    return text


def scrub(text, secrets):
    return one_line(without(text, secrets), LIMITS["maxLogChars"])


class LogLines:
    """Logs the lines of one moment, and counts those past the most, which their caller gives again another time."""

    def __init__(self):
        self.logged = self.more = 0

    def add(self, line):
        if self.logged == LIMITS["maxLogLines"]:
            self.more += 1
            return False
        self.logged += 1
        log(line)
        return True

    def end(self):
        if self.more:
            log("more lines like these follow later: %d" % self.more)


def log_fresh(lines, said):
    """Logs the lines that are not in said, the ones the list before gave, and returns the ones this list gave."""
    fresh = LogLines()
    now_said = {line for line in dict.fromkeys(lines) if line in said or fresh.add(line)}
    fresh.end()
    return now_said


def log_refusals(sent, refused, logged, what):
    """Logs each refused one of sent, pairs of a key and its name, that was not logged with that reason already, and keeps it in logged."""
    said, lines = {}, LogLines()
    for index, reason in refused:
        if not 0 <= index < len(sent):
            lines.add("mitstack refused a %s %d, which this request does not hold" % (what, index))
            continue
        key, name = sent[index]
        known = reason in (logged.get(key, ""), said.get(key, ""))
        said[key] = reason if known or lines.add("mitstack refused %s (%s)" % (name, reason)) else None
    for key, _ in sent:
        logged.pop(key, None)
    logged.update(said)
    lines.end()


def encoded(value):
    """Returns value as the compact JSON the Go form writes, which escapes the two Unicode line separators."""
    text = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
    return text.replace("\u2028", "\\u2028").replace("\u2029", "\\u2029").encode()


def canonical(value):
    """Returns a value read_exact gave as the compact JSON the Go form writes, with its keys in order and its numbers as they stand."""
    if isinstance(value, dict):
        members = {without_surrogates(name): member for name, member in value.items()}
        return b"{" + b",".join(encoded(name) + b":" + canonical(members[name]) for name in sorted(members)) + b"}"
    if isinstance(value, list):
        return b"[" + b",".join(map(canonical, value)) + b"]"
    if isinstance(value, Number):
        return value.text.encode()
    return encoded(without_surrogates(value) if isinstance(value, str) else value)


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


def read_time(given):
    """Returns the microseconds since 1970 of an RFC 3339 time from 1970 on, with any zone and any number of decimals, and raises BadTime for anything else."""
    found = isinstance(given, str) and re.fullmatch(
        r"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]+))?(?:Z|([+-])([01][0-9]|2[0-3]):([0-5][0-9]))", given)
    if not found:
        raise BadTime
    local, decimals, sign, hours, minutes = found.groups()
    try:
        at = datetime.datetime(*map(int, re.split("[-T:]", local)), tzinfo=datetime.timezone.utc)
    except ValueError:
        raise BadTime from None
    ahead = int((sign or "+") + "1") * (int(hours or 0) * 60 + int(minutes or 0)) * 60 * SECOND
    micros = (at - EPOCH) // datetime.timedelta(microseconds=1) + int((decimals or "")[:6].ljust(6, "0")) - ahead
    if micros < 0:
        raise BadTime
    return micros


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


def read_at(read, sent_at, now):
    """Returns a reading as a request of sent_at, made at the reading now, states it, by its greater age of the two: the wall clock can
    be set, and the other one stands still while the host sleeps."""
    return sent_at - max(round((now[0] - read[0]) * SECOND), now[1] - read[1])


class Times:
    """The times a sender does not go back behind, in microseconds: accepted is the newest of a request mitstack took, counts the
    newest mitstack may have stored, so also one it answered with a 5xx or not at all, and issued the one the next must lie past."""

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
                f.flush()
                # A power loss after the rename would otherwise leave an empty file.
                os.fsync(f.fileno())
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
        # The facts it states, as triples of a name, its time and its value.
        self.facts = []
        self.key_set = None
        self.list = self.complete = False
        # The newest round of facts at its making, and the one it vouches for or NEVER.
        self.round = self.holds = NEVER


class Vouching:
    """Decides until when mitstack may take every fact it holds of this sender as still true, which covers no value that was not read again."""

    def __init__(self):
        # When the oldest fact of the newest hand-over was read, or NEVER while a fact of it gives no time it can have been read at.
        self.round = NEVER
        # What mitstack holds since the newest complete list it took, with None where that is unsure, and None itself without such a list.
        self.stated = None
        # The newest round mitstack holds in full, and the newest one it was told of.
        self.held = self.told = NEVER
        # When a complete list must take out a name that is no longer handed over, or None.
        self.list_at = None
        # The line that says why mitstack is not told, until it is told again.
        self.said = ""

    def holds(self, whole):
        """Returns the round the next request vouches for, and NEVER when there is nothing new to say."""
        return NEVER if whole or self.held <= self.told else self.held

    def handed_over(self, facts, quiet_until):
        self.round = min((NEVER if fact["ahead"] else fact["read"] for fact in facts.values()), default=NEVER)
        # mitstack still holds the round before this one, unless a request says otherwise.
        before = self.held
        self.check(facts, quiet_until)
        if self.held == NEVER:
            self.held = before

    def unsure(self, facts):
        if self.stated is not None:
            self.stated.update((name, None) for name, _, _ in facts)

    def failed(self):
        self.stated, self.held, self.list_at = None, NEVER, None

    def check(self, current, quiet_until):
        """Sets held to the newest round when mitstack holds each of its facts and no other, and has a complete list go at quiet_until when it holds another."""
        stated = self.stated or {}
        same = bool(current) and stated == {name: fact["value"] for name, fact in current.items()}
        self.held = self.round if same else NEVER
        if stated.keys() <= current.keys():
            self.list_at = None
        elif self.list_at is None:
            self.list_at = quiet_until

    def taken(self, req, values, refused):
        """Records a request mitstack took, with the values of its facts but the refused ones, and why it refused factsHoldAt or ""."""
        if req.complete:
            self.stated = {}
        if self.stated is not None:
            self.stated.update(values)
        if req.list:
            self.told = max(self.told, req.round)
        if not refused and req.holds != NEVER:
            self.told = req.holds

    def log(self, untold, refused, vouched):
        """Logs once why mitstack is not told that the facts still hold, and once that it is told again."""
        line = ""
        if untold:
            line = "mitstack is not told that the facts still hold, since " + untold
        elif refused:
            line = "mitstack refused factsHoldAt (%s)" % refused
        if line and line != self.said:
            self.said = line
            log(line)
        elif not line and self.said and vouched:
            self.said = ""
            log("mitstack is told again that the facts still hold")


class Facts:
    """Decides which facts the next request holds, and states each with the time its reading began."""

    def __init__(self):
        # Each fact has its value as JSON, its reading, whether its time lay ahead of the clock, so nobody knows how old the reading is,
        # the value and the time mitstack may have stored last, and refused, whether mitstack refused this value: it goes as null until
        # it changes or the next list, since a reader would go on with the value before it.
        self.current = {}
        self.pending = set()
        self.refused = {}
        self.dropped = 0
        self.said = set()
        self.vouched = Vouching()

    def take(self, facts, wall, now, quiet_until):
        kept, lines, left_out, size = {}, [], [], 0
        for name, value, at, fault in facts:
            if not name or not is_text(name, LIMITS["maxNameChars"]):
                lines.append("the fact %s is left out, since its name is no text of 1 to %d characters"
                             % (encoded(one_line(name, LIMITS["maxLogChars"])).decode(), LIMITS["maxNameChars"]))
                continue
            if not fault and len(value) > LIMITS["maxFactBytes"]:
                fault = "its value is over %d bytes" % LIMITS["maxFactBytes"]
            if fault:
                # A reader waits on null, and would go on with the last value of a fact left out.
                value = NULL
            twice = name in kept
            size -= len(kept[name]["value"]) if twice else 0
            if not twice and len(kept) == LIMITS["maxFactNames"] or size + len(value) > LIMITS["maxFactsBytes"]:
                # mitstack would drop another name for one past its limits, and the two would take turns.
                kept.pop(name, None)
                left_out.append(name)
                continue
            size += len(value)
            if fault:
                lines.append("the fact %s is stated as null, since %s" % (name, fault))
            if twice:
                lines.append("the fact %s is listed twice, and its last entry counts" % name)
            before = self.current.get(name, {"value": None, "sent": (None, 0), "refused": False})
            same, read, ahead = before["value"] == value, (now, wall), at is not None and at > wall
            if ahead and same:
                read = before["read"]
            elif at is not None and not ahead:
                read = (now - (wall - at) / SECOND, at)
            kept[name] = {"value": value, "read": read, "ahead": ahead, "sent": before["sent"], "refused": before["refused"] and same}
        if left_out:
            lines.insert(0, "facts left out, since mitstack keeps %d names and %d bytes of values of one sender: %d, from %s on"
                         % (LIMITS["maxFactNames"], LIMITS["maxFactsBytes"], len(left_out), left_out[0]))
        changed = {name for name, held in kept.items() if name not in self.current or self.current[name]["value"] != held["value"]}
        self.pending = {name for name in self.pending | changed if name in kept}
        self.refused = {name: reason for name, reason in self.refused.items() if name in kept}
        self.current = kept
        self.vouched.handed_over(kept, quiet_until)
        self.said = log_fresh(lines, self.said)

    def list_all(self):
        for held in self.current.values():
            held["refused"] = False
        self.pending = set(self.current)

    def accepted(self, req, refused, quiet_until):
        """Records the facts of a request mitstack took, as triples of a name, a time and a value."""
        log_refusals([(name, "the fact " + name) for name, _, _ in req.facts], refused.facts, self.refused, "fact")
        if refused.facts_dropped and not self.dropped:
            log("mitstack dropped facts of this sender to hold its limits: %d" % refused.facts_dropped)
        self.dropped = refused.facts_dropped
        values = {name: value for name, _, value in req.facts}
        for index, _ in refused.facts:
            if not 0 <= index < len(req.facts):
                continue
            name, _, value = req.facts[index]
            values.pop(name, None)
            if name in self.current and self.current[name]["value"] == value != NULL:
                self.current[name]["refused"] = True
                self.pending.add(name)
        self.vouched.taken(req, values, refused.facts_hold_at)
        self.vouched.check(self.current, quiet_until)
        return {name for name, _, _ in req.facts} - values.keys()

    def untold(self, refused, no_list):
        """Returns what keeps every fact from being vouched for until something other than a sign of life ends it, or ""."""
        for name, held in sorted(self.current.items()):
            if held["ahead"]:
                return "the time of the fact %s lies ahead of the clock" % name
            if held["refused"] or name in refused:
                return "it refused the fact %s" % name
        needs_list = self.current and (self.vouched.stated is None or self.vouched.list_at is not None)
        return no_list + " and no list is complete" if needs_list and no_list else ""

    def fitting(self, sent_at, now, room):
        """Returns the pending facts that fit into room bytes, as triples of a name, its time and its value, and the JSON member that states them."""
        start, end = b',"facts":[', b"]"
        room -= len(start) + len(end)
        facts, texts = [], []
        for name in sorted(self.pending):
            held = self.current[name]
            value = NULL if held["refused"] else held["value"]
            # A time before the one mitstack may hold, or that very time for a changed value, would have mitstack pass this one over.
            sent, newest = held["sent"]
            at = max(read_at(held["read"], sent_at, now), newest + (value != sent))
            text = b'{"name":' + encoded(name) + b',"value":' + value + b',"at":' + encoded(stamp(at)) + b"}"
            room -= len(text) + 1
            if len(facts) == LIMITS["maxFacts"] or room < 0:
                break
            facts.append((name, at, value))
            texts.append(text)
        self.pending -= {name for name, _, _ in facts}
        self.vouched.unsure(facts)
        return facts, start + b",".join(texts) + end if facts else b""

    def went(self, facts):
        """Records facts that left in a request, which mitstack may have stored."""
        for name, at, value in facts:
            self.current[name]["sent"] = (value, at)

    def ran_ahead(self, accepted):
        """Takes back each time past accepted, the newest request mitstack took, since mitstack refuses a fact from ahead of its clock."""
        for held in self.current.values():
            value, at = held["sent"]
            held["sent"] = (value, min(at, accepted))


class KeySet:
    """Decides when a request states the key set, and proves it until mitstack takes it."""

    def __init__(self, prove):
        self.prove = prove
        self.current = self.taken = None
        self.pending = False
        self.refused = self.said_of_proof = ""
        # When a refused set goes again.
        self.again_at = float("-inf")
        self.said = set()

    def take(self, key_set):
        lines = []
        if len(key_set) > LIMITS["maxKeySetBytes"]:
            lines.append("the key set is left out, since it is no JSON object of at most %d bytes" % LIMITS["maxKeySetBytes"])
        elif key_set != self.current:
            self.current, self.pending, self.refused = key_set, True, ""
        self.said = log_fresh(lines, self.said)

    def member(self, whole, now):
        """Returns the key set's members for a request with a complete list, a changed set or a refused one whose time has come."""
        if self.current is None or not (whole or self.pending or self.refused and now >= self.again_at):
            return b""
        self.pending = False
        proof = "" if self.current == self.taken else self.proof()
        return b',"keySet":' + self.current + (b',"jwksProof":' + encoded(proof) if proof else b"")

    def proof(self):
        """Returns the proof of a changed set, or "" when the prover has none or fails, since the states and facts still go out."""
        said = proof = ""
        try:
            proof = self.prove(self.current)
        except Unsigned as e:
            said = "the key set goes without a proof of its change (%s)" % e
        if said and said != self.said_of_proof:
            log(said)
        self.said_of_proof = said
        return proof

    def settle(self, refused, again_at):
        """Records what mitstack answered to the key set of a request it took, and when a refused one goes again."""
        if not refused:
            self.taken = self.current
        elif refused != self.refused:
            log("mitstack refused the key set (%s)" % refused)
        self.refused, self.again_at = refused, again_at

    def unsure(self):
        """Records that mitstack may hold the set of a request without an answer, so the set it took before needs a proof again."""
        if self.current != self.taken:
            self.taken = None


class Sender:
    """Decides what the next request holds and when it is due, as the ledger of the Go form does, and sends it."""

    def __init__(self, call, time_file, wall, mono, random, prove_key_set):
        self.call, self.wall, self.mono, self.random = call, wall, mono, random
        self.facts = Facts()
        self.key_set = KeySet(prove_key_set)
        self.times = Times(time_file)
        self.known = self.left_out = False
        self.current = {}
        self.pending = []
        self.need_list = True
        self.not_before = self.quiet_until = self.list_at = float("-inf")
        self.failures = 0
        self.said_of_states = set()
        # The resources whose newest message mitstack refused, with the reason that was logged, or None.
        self.refused = {}
        # When they go again although facts or a key set leave no quiet for a sign of life.
        self.again_at = float("-inf")
        self.said_no_fit = False

    def run(self, inbox):
        """Sends until inbox raises EOFError, and returns whether nothing was left to send."""
        while True:
            wait = self.wait()
            if wait is not None and wait <= 0:
                self.send()
                wait = 0
            try:
                got = inbox(wait)
            except EOFError:
                break
            if got is not None:
                self.take(*got)
        if self.known and (self.need_list or self.pending):
            log("the sender ends with states mitstack did not take")
            return False
        if self.pending_beside_states():
            log("the sender ends with facts or a key set mitstack did not take")
            return False
        return True

    def pending_beside_states(self):
        return bool(self.facts.pending) or self.key_set.pending

    def wait(self):
        if not self.known:
            return None
        due = self.not_before
        if not self.need_list and not self.pending and not self.pending_beside_states():
            due = max(due, min(self.next_list(), self.quiet_until))
        return due - self.mono()

    def take(self, given, wall, now):
        """Records what one line of the input gave, as heard returns it, with the time it arrived on both clocks."""
        if "keySet" in given:
            self.key_set.take(given["keySet"])
        if "facts" in given:
            self.facts.take(given["facts"], wall, now, self.quiet_until)
        if "states" in given:
            self.take_states(given["states"], wall)

    def take_states(self, states, wall):
        kept, lines, self.left_out = clean(states)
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
        self.refused = {key: reason for key, reason in self.refused.items() if key in kept}
        if not self.need_list:
            self.pending += in_order(changed)
        self.said_of_states = log_fresh(lines, self.said_of_states)

    def list_due(self, now):
        return self.need_list or now >= self.next_list()

    def next_list(self):
        """Returns when the next list goes: each hour, and early to take a fact's name out, which only a list that can be complete does."""
        early = self.facts.vouched.list_at
        return self.list_at if early is None or self.left_out or self.said_no_fit else min(early, self.list_at)

    def request(self):
        """Makes the next request, marked complete when a list is due, its states fit and no entry was left out; facts wait until no
        state is left over."""
        wall, now = self.wall(), self.mono()
        req = Request(self.times.next(wall), self.times.counts)
        self.times.counts = req.sent_at
        req.list = whole = self.list_due(now)
        req.round, req.holds = self.facts.vouched.round, self.facts.vouched.holds(whole)
        if whole:
            self.facts.list_all()
        if whole or not self.pending and (now >= self.again_at or not self.pending_beside_states()):
            self.pending = in_order(self.current[key] for key in (self.current if whole else self.refused) if key in self.current)
            for state in self.pending:
                state["at"] = min(state["at"], req.sent_at)
        key_set = self.key_set.member(whole, now)
        req.key_set = bool(key_set)
        holds = b"" if req.holds == NEVER else b',"factsHoldAt":' + encoded(stamp(read_at(req.holds, req.sent_at, (now, wall))))
        texts, size = self.fitting(len(envelope(req.sent_at, False)) + len(key_set) + len(holds))
        fits = len(texts) == len(self.pending)
        if whole:
            if not fits and not self.said_no_fit:
                log("the states of all resources do not fit one request, so they go in several and mitstack gets no complete list")
            self.said_no_fit = not fits
            self.need_list, self.list_at = False, now + LIMITS["listSeconds"]
        req.messages, req.left = self.pending[: len(texts)], self.pending[len(texts):]
        facts = b""
        if not req.left:
            req.facts, facts = self.facts.fitting(req.sent_at, (now, wall), LIMITS["maxBodyBytes"] - size)
        req.complete = whole and fits and not self.left_out
        req.body = envelope(req.sent_at, req.complete)[:-2] + b",".join(texts) + b"]" + facts + key_set + holds + b"}"
        self.pending = []
        return req

    def fitting(self, size):
        """Returns the pending messages one request holds beside size bytes, as JSON, and that request's size at most."""
        texts = []
        for state in self.pending:
            text = encoded(message(state))
            if texts and (len(texts) == LIMITS["maxMessages"] or size + len(text) + 1 > LIMITS["maxBodyBytes"]):
                break
            size += len(text) + 1
            texts.append(text)
        return texts, size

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
        self.facts.went(req.facts)
        if self.failures:
            log("mitstack takes the states again, failed sends before this one: %d" % self.failures)
        self.failures = 0
        self.times.accepted = req.sent_at
        self.times.keep()
        self.pending = req.left + self.pending
        now = self.mono()
        self.not_before = now + LIMITS["sendGapSeconds"]
        self.quiet_until = now + LIMITS["signOfLifeSeconds"]
        if refused.messages:
            self.again_at = self.quiet_until
        log_refusals([(key_of(state), "%s/%s" % key_of(state)) for state in req.messages], refused.messages, self.refused, "message")
        refused_facts = self.facts.accepted(req, refused, self.quiet_until)
        no_list = "an entry of the states was left out" if self.left_out else "the states do not fit one request" if self.said_no_fit else ""
        self.facts.vouched.log(self.facts.untold(refused_facts, no_list), refused.facts_hold_at, req.holds != NEVER)
        if req.key_set:
            self.key_set.settle(refused.key_set, self.quiet_until)

    def failed(self, req, problem, asked, ahead, stored_nothing):
        self.failures += 1
        self.facts.vouched.failed()
        if not stored_nothing:
            self.facts.went(req.facts)
            if req.key_set:
                self.key_set.unsure()
        if ahead:
            self.times.counts = self.times.accepted
            self.facts.ran_ahead(self.times.accepted)
        elif stored_nothing:
            self.times.counts = req.counted_before
        if stored_nothing:
            self.times.issued = self.times.counts
        self.times.keep()
        self.pending, self.need_list = [], True
        # The exponent is bounded, or a sender that fails for months would compute a number of thousands of digits.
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
    """Returns the states as mitstack takes them, keyed by resource, the log lines that asks for, and whether any was left out."""
    kept, lines, left_out = {}, [], False
    for given in states:
        state = {name: given.get(name) or "" for name in FIELDS}
        key = key_of(state)
        if not all(name and is_text(name, LIMITS["maxNameChars"]) for name in key):
            lines.append("the entry %s is left out, since its subscription or its resource is no name of 1 to %d characters"
                         % (encoded(one_line("%s/%s" % key, LIMITS["maxLogChars"])).decode(), LIMITS["maxNameChars"]))
            left_out = True
            continue
        if state["state"] not in STATES:
            lines.append("%s/%s is left out, since its state is none of ok, degraded, down and changing" % key)
            left_out = True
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
    return kept, lines, left_out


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


class Refused:
    """What mitstack did not take of a request it took: messages and facts as pairs of index and reason, the reasons for the key set and
    for factsHoldAt, and how many facts it dropped."""

    def __init__(self, said):
        self.messages = read_pairs(said.get("refused"))
        self.facts = read_pairs(said.get("refusedFacts") or [])
        self.key_set = one_line(said.get("keySetRefused") or "", LIMITS["maxLogChars"])
        self.facts_hold_at = one_line(said.get("factsHoldAtRefused") or "", LIMITS["maxLogChars"])
        self.facts_dropped = said.get("factsDropped") or 0
        if type(self.facts_dropped) is not int:
            raise TypeError("the number of dropped facts is no whole number")


def read_refused(raw):
    """Returns what mitstack's answer refuses, or None for a body that is not its own."""
    try:
        return Refused(read_json(raw))
    except (AttributeError, TypeError):
        return None


def read_pairs(refused):
    pairs = [(refusal.get("index"), refusal.get("reason")) for refusal in refused]
    if not all(type(index) is int and isinstance(reason, str) for index, reason in pairs):
        raise TypeError("a refusal names no index or no reason")
    return [(index, one_line(reason, LIMITS["maxLogChars"])) for index, reason in pairs]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    """Keeps the token from following a redirect to another host; a redirect answers as the HTTP error it is."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


# An empty ProxyHandler sends the token straight to mitstack, never through a proxy the environment names.
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect)


class Caller:
    """Signs each body, posts it, and keeps the token, the proofs and the body out of what it returns and raises."""

    def __init__(self, args):
        self.args = args
        self.key_set_proof = ""

    def __call__(self, body):
        try:
            with open(self.args.token_file, encoding="utf-8") as f:
                token = f.read().strip()
        except (OSError, ValueError) as e:
            raise Unsent("the report token could not be read (%s)" % (getattr(e, "strerror", None) or type(e).__name__)) from None
        # An HTTP library's error for a token it cannot send repeats the token in a form no search for it finds.
        if not re.fullmatch(r"[!-~]+", token):
            raise Unsent("the report token could not be read (its file holds no token)")
        try:
            proof = self.sign("proof", self.args.key_file, self.args.kid, body, [token, body.decode()])
        except Unsigned as e:
            raise Unsent("the request could not be signed (%s)" % e) from None
        secrets = [token, proof, self.key_set_proof, body.decode()]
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

    def prove_key_set(self, key_set):
        """Returns the old key's proof of key_set, or "" while the host keeps no old key."""
        self.key_set_proof = ""
        if self.args.old_key_file and os.path.exists(self.args.old_key_file):
            self.key_set_proof = self.sign("keyset-proof", self.args.old_key_file, self.args.old_kid, key_set, [])
        return self.key_set_proof

    def sign(self, mode, key_file, kid, content, secrets):
        """Returns the proof the signer gives of content, and keeps secrets out of what it raises."""
        try:
            with tempfile.NamedTemporaryFile() as f:
                f.write(content)
                f.flush()
                cmd = [self.args.sign, mode, key_file, kid, self.args.origin, f.name, str(int(time.time()))]
                proof = subprocess.run(cmd, check=True, capture_output=True, text=True, stdin=subprocess.DEVNULL,
                                       timeout=LIMITS["callTimeoutSeconds"]).stdout.strip()
        except subprocess.CalledProcessError as e:
            raise Unsigned(scrub(e.stderr or "exit %d" % e.returncode, secrets)) from None
        except subprocess.TimeoutExpired:
            raise Unsigned("the signer did not end in time") from None
        except (OSError, ValueError) as e:
            raise Unsigned(scrub(str(e), secrets)) from None
        if not re.fullmatch(r"[!-~]+", proof):
            raise Unsigned("the signer gave no proof")
        return proof


def read_answer(resp, deadline):
    """Reads until the answer ends or passes the longest one, and gives up at the deadline however slowly the rest comes."""
    raw = b""
    while len(raw) <= LIMITS["maxAnswerBytes"]:
        chunk = resp.read1(READ_CHUNK)
        if not chunk:
            # read1 ends a cut-off answer like a whole one, and leaves the bytes it still expects here.
            if resp.length:
                raise ConnectionError("the answer broke off")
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


def read_exact(text):
    """Returns the JSON text as Python values with each number as it was written, and raises ValueError for NaN and Infinity, which are no JSON."""
    def refuse(name):
        raise ValueError(name + " is no JSON")
    return json.loads(text, parse_int=Number, parse_float=Number, parse_constant=refuse)


def heard(line):
    """Returns the states, the facts and the key set of an input line read_exact gave, and raises ValueError for any other line."""
    given = {"states": line} if isinstance(line, list) else line
    if not isinstance(given, dict) or not given or given.keys() - {"states", "facts", "keySet"}:
        raise ValueError("the line holds something else than states, facts and a key set")
    if not is_states(given.get("states", [])) or not isinstance(given.get("facts", []), list):
        raise ValueError("the states or the facts are no list")
    if not isinstance(given.get("keySet", {}), dict):
        raise ValueError("the key set is no object")
    kept = dict(given)
    if "facts" in given:
        kept["facts"] = [heard_fact(fact) for fact in given["facts"]]
    if "keySet" in given:
        kept["keySet"] = canonical(given["keySet"])
    return kept


def heard_fact(fact):
    """Returns a fact's name, its value as JSON, its time in microseconds or None for now, and why it cannot be stated as it is, or ""."""
    if not isinstance(fact, dict) or not isinstance(fact.get("name", ""), str):
        raise ValueError("a fact is no object with a name")
    name, at = fact.get("name", ""), fact.get("at")
    if "value" not in fact:
        return name, None, None, "its value is no JSON"
    try:
        return name, canonical(fact["value"]), None if at is None else read_time(at), ""
    except BadTime:
        return name, None, None, "its time is no RFC 3339 time from 1970 on"


def read_input(lines, inbox):
    """Puts what each input line gives on inbox with the time it arrived, then the exception that ends the sender."""
    try:
        for line in lines:
            try:
                given = heard(read_exact(line))
            except (ValueError, RecursionError):
                raise BadInput("a line of the input is no JSON list of states") from None
            # Both clocks are read here, since the sender may take the line only after a slow answer to its request.
            inbox.put((given, time.time_ns() // 1000, time.monotonic()))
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
    for name in ("--old-key-file", "--old-kid"):
        parser.add_argument(name)
    args = parser.parse_args(argv)
    if bool(args.old_key_file) != bool(args.old_kid):
        parser.error("--old-key-file and --old-kid go together")
    at = urllib.parse.urlsplit(args.origin)
    if not at.netloc or "@" in at.netloc or args.origin != "https://" + at.netloc:
        parser.error("--origin is not an https origin such as https://api.example.com")
    return args


def main(argv):
    args = parse_args(argv)
    caller = Caller(args)
    try:
        sender = Sender(call=caller, time_file=args.time_file, wall=lambda: time.time_ns() // 1000, mono=time.monotonic,
                        random=randomness.random, prove_key_set=caller.prove_key_set)
    except (OSError, ValueError) as e:
        log("the time file cannot be used, so the sender stops: %s" % e)
        return 1
    inbox = queue.Queue()
    threading.Thread(target=read_input, args=(sys.stdin.buffer, inbox), daemon=True).start()
    try:
        return 0 if sender.run(next_input(inbox)) else 1
    except BadInput as e:
        log("%s, so the sender stops" % e)
        return EXIT_BAD_INPUT


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
