"""Fail unless every rule in .semgrep.yml fires on deploy/semgrep-selftest."""
import json, re, shutil, subprocess, sys, tempfile
from pathlib import Path

root = Path(__file__).resolve().parents[2]
rules = set(re.findall(r"^  - id: ([a-z0-9-]+)$", (root / ".semgrep.yml").read_text(encoding="utf-8"), re.M))
semgrep = sys.argv[1] if len(sys.argv) > 1 else "semgrep"

with tempfile.TemporaryDirectory() as tmp:
    for f in (root / "deploy/semgrep-selftest").glob("*.txt"):
        shutil.copy(f, Path(tmp) / f.name.removesuffix(".txt"))
    out = subprocess.run(
        [semgrep, "scan", "--config", str(root / ".semgrep.yml"), "--metrics=off", "--json", tmp],
        capture_output=True, text=True, encoding="utf-8", check=False,
    )
    fired = {r["check_id"].rsplit(".", 1)[-1] for r in json.loads(out.stdout)["results"]}

missing = sorted(rules - fired)
if missing:
    print("semgrep rules that no longer fire on their bad examples:", ", ".join(missing))
    sys.exit(1)
print(f"all {len(rules)} semgrep rules fire on their bad examples")
