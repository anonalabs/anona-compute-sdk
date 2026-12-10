"""Run batch work on a half-price Tide sandbox, and save it when the sandbox is warned.

A Tide sandbox can be stopped at any time. It is warned first: a risk warning,
then a notice about two minutes before it is stopped, when every process in it
is sent SIGTERM. So the worker traps TERM and writes out what it has done.
"""
import time

from anona_compute import Sandbox, interruption  # pip install anona-compute

WORKER = """
i=0
trap 'echo "stopped at step $i" > /home/user/checkpoint; exit 0' TERM
while true; do i=$((i+1)); echo "$i" > /home/user/progress; sleep 1; done
"""

sbx = Sandbox.create("base", spot=True, timeout=600)
try:
    sbx.files.write("/home/user/worker.sh", WORKER)
    sbx.commands.run("bash /home/user/worker.sh", background=True)
    for _ in range(6):
        time.sleep(10)
        state = interruption(sbx)  # reads the sandbox's metadata
        if not state:
            print("no warning; step", sbx.files.read("/home/user/progress").strip())
        elif state.level == "risk":
            print("risk warning since", state.since, "- a good moment to save work")
        else:
            print("stopping at", state.interrupt_at, "- the worker got SIGTERM")
            time.sleep(2)
            print(sbx.files.read("/home/user/checkpoint"))
            break
    # The same state is a file inside the sandbox, for code that runs there.
    print(sbx.commands.run("cat /run/anona/interruption 2>/dev/null || echo 'no warning'").stdout)
finally:
    sbx.kill()
