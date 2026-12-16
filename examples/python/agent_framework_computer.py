"""Give an agent a sandbox as its computer: the agent loop runs here, its tools act in one sandbox.

Needs `pip install anona-compute "openai-agents==0.27.0"` and OPENAI_API_KEY.
Set AGENT_MODEL to pick a model; otherwise the framework's default is used.
"""
import os

from agents import Agent, Runner, function_tool
from anona_compute import Sandbox
from e2b import CommandExitException

MAX_CHARS = 4000  # what one tool call may send back to the model


def clip(text: str) -> str:
    if len(text) <= MAX_CHARS:
        return text
    return text[:MAX_CHARS] + f"\n[cut: {len(text) - MAX_CHARS} more characters]"


def build_agent(sbx: Sandbox, model=None) -> Agent:
    @function_tool
    def run_command(command: str) -> str:
        """Run a shell command in the sandbox. Returns the exit code, stdout and stderr."""
        try:
            r = sbx.commands.run(command, timeout=60)
        except CommandExitException as e:  # a non-zero exit is an answer, not a crash
            r = e
        return clip(f"exit code {r.exit_code}\nstdout:\n{r.stdout}\nstderr:\n{r.stderr}")

    @function_tool
    def write_file(path: str, content: str) -> str:
        """Write a text file in the sandbox. Creates folders and replaces the file."""
        sbx.files.write(path, content)
        return f"wrote {len(content)} characters to {path}"

    @function_tool
    def read_file(path: str) -> str:
        """Read a text file from the sandbox."""
        try:
            return clip(sbx.files.read(path))
        except Exception as e:  # tell the model, so it can try another path
            return f"could not read {path}: {e}"

    return Agent(
        name="Sandbox worker",
        instructions=(
            "You work on a Linux computer through your tools. Your home folder is /home/user. "
            "Python 3 is installed. Check your work by running it, then say what you did."
        ),
        tools=[run_command, write_file, read_file],
        model=model or os.environ.get("AGENT_MODEL"),
    )


def main() -> None:
    task = (
        "Write /home/user/slug.py with a function slugify(text) that lowercases the text, "
        "turns every run of other characters into one hyphen, and trims hyphens from both ends. "
        "Write /home/user/test_slug.py with unittest tests, run them, and fix anything that fails."
    )
    # The sandbox is the agent's whole computer. The with block deletes it at the end.
    with Sandbox.create("base", timeout=900) as sbx:
        agent = build_agent(sbx)
        result = Runner.run_sync(agent, task, max_turns=12)
        print(result.final_output)
        print("--- /home/user/slug.py")
        print(sbx.files.read("/home/user/slug.py"))


if __name__ == "__main__":
    main()
