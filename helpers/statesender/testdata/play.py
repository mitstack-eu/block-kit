"""Plays one scenario against the script form on a clock of its own, and prints what the script sent and logged.

Usage: play.py SCRIPT SCENARIO TIME_FILE
It exists so the script meets the scenarios the Go form meets, without waiting for real time.
"""
import datetime
import importlib.util
import json
import sys


class Played:
    def __init__(self, scenario):
        self.answers = list(scenario.get("answers", []))
        self.steps = list(scenario["steps"])
        self.end = scenario["end"]
        self.start = int(datetime.datetime.fromisoformat(scenario["start"].replace("Z", "+00:00")).timestamp()) * 1000000
        self.elapsed = 0.0
        self.off = 0.0

    def mono(self):
        return self.elapsed

    def wall(self):
        return self.start + round((self.elapsed + self.off) * 1000000)

    def line(self, kind, text):
        print("+%gs %s %s" % (self.elapsed, kind, text))

    def call(self, body):
        """Returns the status, the Retry-After and the body of the next answer."""
        self.line("POST", body.decode())
        answer = self.answers.pop(0) if self.answers else {}
        if "none" in answer:
            raise SCRIPT.Unanswered(answer["none"])
        body = answer.get("body", {"stored": 0, "unchanged": 0, "refused": []})
        return answer.get("status", 200), answer.get("retryAfter"), answer.get("text", json.dumps(body)).encode()

    def inbox(self, wait):
        """Moves the clock to the next step or by wait, whichever comes first, and returns the step's list."""
        at = self.steps[0]["at"] if self.steps else self.end
        if wait is not None and self.elapsed + wait < at:
            self.elapsed += wait
            return None
        self.elapsed = float(at)
        if not self.steps or (self.steps[0].get("restart") and not self.steps[0].get("restarted")):
            raise EOFError
        step = self.steps.pop(0)
        if not step.get("restarted"):
            self.off = step.get("clockOff", self.off)
        said = {name: step["exact"][name] for name in ("states", "facts", "keySet") if name in step}
        return (SCRIPT.heard(said), self.wall()) if said else None

    def restarts(self):
        if not self.steps:
            return False
        self.steps[0]["restarted"] = True
        self.off = self.steps[0].get("clockOff", self.off)
        return True


def main(script, scenario_file, time_file):
    global SCRIPT
    spec = importlib.util.spec_from_file_location("send_states", script)
    SCRIPT = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(SCRIPT)
    with open(scenario_file, encoding="utf-8") as f:
        text = f.read().split("\n---\n")[0]
    scenario = json.loads(text)
    # The script's own parser keeps each number of a fact as it was written.
    for step, exact in zip(scenario["steps"], SCRIPT.read_exact(text)["steps"]):
        step["exact"] = exact
    SCRIPT.LIMITS.update(scenario.get("limits", {}))
    played = Played(scenario)
    SCRIPT.log = lambda text: played.line("LOG", "state-sender: " + text)
    while True:
        sender = SCRIPT.Sender(call=played.call, time_file=time_file, wall=played.wall, mono=played.mono,
                               random=lambda: scenario["random"], prove_key_set=lambda key_set: "a-key-set-proof")
        sender.run(played.inbox)
        if not played.restarts():
            return


if __name__ == "__main__":
    main(*sys.argv[1:])
