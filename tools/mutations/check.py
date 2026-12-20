"""Prove that selected regressions fail their intended assertion."""

import json
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
# Source file, qualified test, original text, replacement, expected assertion.
CASES = json.loads(Path(__file__).with_name("cases.json").read_text())


def run(package, test, overlay=None):
    args = ["go", "test", "-count=1", "-json", "-run", f"^{test}$"]
    if overlay:
        args.append(f"-overlay={overlay}")
    result = subprocess.run([*args, f"./{package}"],
                            cwd=ROOT, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=180)
    try:
        events = [json.loads(line) for line in result.stdout.splitlines()]
    except json.JSONDecodeError as error:
        raise SystemExit(f"{test} emitted invalid JSON\n{result.stderr}\n{result.stdout}") from error
    action = "fail" if overlay else "pass"
    output = "".join(e.get("Output", "") for e in events
                     if e.get("Test", "").split("/")[0] == test)
    if result.returncode != int(bool(overlay)) or not any(
        e.get("Test") == test and e["Action"] == action for e in events
    ):
        raise SystemExit(f"{test} expected {action}\n{result.stderr}\n{result.stdout}")
    return output


def check(directory):
    if not CASES:
        raise SystemExit("empty mutation inventory")
    passed = set()
    required = set((ROOT / "tools/testlog/required.txt").read_text().splitlines())
    for name, label, before, after, message in CASES:
        package, test = label.rsplit('.', 1)
        path = ROOT / name
        target = f"github.com/mbriggs/grail/{label}"
        if target not in required:
            raise SystemExit(f"control needs a required standalone test: {target}")
        source = path.read_text()
        if source.count(before) != 1:
            raise SystemExit(f"stale replacement in {name}: {before}")
        if label not in passed:
            run(package, test)
            passed.add(label)
        mutant = directory / path.name
        mutant.write_text(source.replace(before, after))
        overlay = directory / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(path): str(mutant)}}))
        output = run(package, test, overlay)
        if message not in output:
            raise SystemExit(f"{test} missed {message!r}\n{output}")
        print(f"{test} caught {before!r} -> {after!r}", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        check(Path(temp))
