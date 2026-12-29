import json
import os
import sys
import time
from pathlib import Path


def main() -> int:
    folder = Path(os.environ["FAKE_DEVSY_DIR"])
    calls = folder / "calls"
    made = calls.read_text().splitlines() if calls.exists() else []
    with calls.open("a") as log:
        log.write(json.dumps(sys.argv[1:]) + "\n")
    replies = json.loads((folder / "replies.json").read_text())
    reply = replies[len(made)]
    if delay := reply.get("delay"):
        time.sleep(delay)
    sys.stdout.buffer.write(reply.get("stdout", "").encode())
    sys.stderr.buffer.write(reply.get("stderr", "").encode())
    return int(reply.get("exit", 0))


sys.exit(main())
