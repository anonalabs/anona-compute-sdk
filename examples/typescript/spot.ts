// Run batch work on a half-price Tide sandbox, and save it when the sandbox is warned.
//
// A Tide sandbox can be stopped at any time. It is warned first: a risk warning,
// then a notice about two minutes before it is stopped, when every process in it
// is sent SIGTERM. So the worker traps TERM and writes out what it has done.
import { Sandbox, interruption, withSpot } from "@anona-labs/compute-sdk";

const WORKER = `
i=0
trap 'echo "stopped at step $i" > /home/user/checkpoint; exit 0' TERM
while true; do i=$((i+1)); echo "$i" > /home/user/progress; sleep 1; done
`;

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

const sbx = await Sandbox.create("base", withSpot({ timeoutMs: 600_000 }));
try {
  await sbx.files.write("/home/user/worker.sh", WORKER);
  await sbx.commands.run("bash /home/user/worker.sh", { background: true });
  for (let n = 0; n < 6; n++) {
    await sleep(10_000);
    const state = interruption(await sbx.getInfo()); // reads the sandbox's metadata
    if (state.level === null) {
      console.log("no warning; step", (await sbx.files.read("/home/user/progress")).trim());
    } else if (state.level === "risk") {
      console.log("risk warning since", state.since, "- a good moment to save work");
    } else {
      console.log("stopping at", state.interruptAt, "- the worker got SIGTERM");
      await sleep(2_000);
      console.log(await sbx.files.read("/home/user/checkpoint"));
      break;
    }
  }
  // The same state is a file inside the sandbox, for code that runs there.
  const r = await sbx.commands.run("cat /run/anona/interruption 2>/dev/null || echo 'no warning'");
  console.log(r.stdout);
} finally {
  await sbx.kill();
}
