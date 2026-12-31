"""Plays one scenario against the script form on a clock of its own, and prints what the script sent and logged.

Usage: play.py SCRIPT SCENARIO TIME_FILE
It exists so the script meets the scenarios the Go form meets, without waiting for real time.
"""
import datetime
import importlib.util
import json
import queue
import sys


class Played:
    def __init__(self, scenario):
        self.answers = list(scenario.get("answers", []))
        self.steps = list(scenario["steps"])
        self.end = scenario["end"]
        self.start = int(datetime.datetime.fromisoformat(scenario["start"].replace("Z", "+00:00")).timestamp()) * 1000000
        self.elapsed = 0.0
        self.off = 0.0
        # What the script's input thread put on its queue and its main loop did not take yet.
        self.heard = queue.Queue()

    def mono(self):
        return self.elapsed

    def wall(self):
        return self.start + round((self.elapsed + self.off) * 1000000)

    def monotonic(self):
        return self.mono()

    def time_ns(self):
        return self.wall() * 1000

    def line(self, kind, text):
        print("+%gs %s %s" % (self.elapsed, kind, text))

    def at_restart(self):
        return bool(self.steps) and self.steps[0].get("restart", False) and not self.steps[0].get("restarted", False)

    def step(self):
        """Moves the clock to the next step, and has the script read the line that step holds."""
        step = self.steps.pop(0)
        self.elapsed = float(step["at"])
        if not step.get("restarted"):
            self.off = step.get("clockOff", self.off)
        said = {name: step["exact"][name] for name in ("states", "facts", "keySet") if name in step}
        if said:
            SCRIPT.read_input([said], self.heard)
            # The end of the scenario ends the input, not the end of one line.
            assert isinstance(self.heard.queue.pop(), EOFError)

    def call(self, body):
        """Returns the status, the Retry-After and the body of the next answer, once the seconds it takes went by."""
        self.line("POST", body.decode())
        answer = self.answers.pop(0) if self.answers else {}
        answered = self.elapsed + answer.get("after", 0)
        while self.steps and self.steps[0]["at"] <= answered and "after" in answer and not self.at_restart():
            self.step()
        self.elapsed = answered
        if "none" in answer:
            raise SCRIPT.Unanswered(answer["none"])
        body = answer.get("body", {"stored": 0, "unchanged": 0, "refused": []})
        return answer.get("status", 200), answer.get("retryAfter"), answer.get("text", json.dumps(body)).encode()

    def inbox(self, wait):
        """Returns the next line the script read, once the clock moved to it, or None once it moved by wait."""
        if self.heard.empty():
            at = self.steps[0]["at"] if self.steps else self.end
            if wait is not None and self.elapsed + wait < at:
                self.elapsed += wait
                return None
            if not self.steps or self.at_restart():
                self.elapsed = float(at)
                raise EOFError
            self.step()
        return None if self.heard.empty() else self.heard.get()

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
    SCRIPT.time, SCRIPT.read_exact = played, lambda line: line
    SCRIPT.log = lambda text: played.line("LOG", "state-sender: " + text)
    while True:
        sender = SCRIPT.Sender(call=played.call, time_file=time_file, wall=played.wall, mono=played.mono,
                               random=lambda: scenario["random"], prove_key_set=lambda key_set: "a-key-set-proof")
        sender.run(played.inbox)
        if not played.restarts():
            return


if __name__ == "__main__":
    main(*sys.argv[1:])
