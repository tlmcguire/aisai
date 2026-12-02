"""Exercise the survey command against four small synthetic archives."""

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from zipfile import ZipFile


class AdvisorySymbolSurveyTest(unittest.TestCase):
    def test_balanced_coverage_uses_only_matching_structured_fields(self):
        script = Path(__file__).with_name("survey-advisory-symbols.py")
        with tempfile.TemporaryDirectory() as directory:
            command = [sys.executable, str(script)]
            for ecosystem, flag, prefix in (
                ("Go", "go", "GO"),
                ("npm", "npm", "GHSA"),
                ("PyPI", "pypi", "PYSEC"),
                ("crates.io", "crates", "RUSTSEC"),
            ):
                archive = Path(directory) / f"{flag}.zip"
                command.extend((f"--{flag}", str(archive)))
                with ZipFile(archive, "w") as entries:
                    for i in range(50):
                        metadata = {}
                        if i < 25:
                            metadata = {"imports": [{"path": "module", "symbols": ["apply"]}]}
                        elif i < 40:
                            metadata = {"modules": ["module"]}
                        record = {
                            "id": f"{prefix}-{i:04d}",
                            "summary": "A description mentioning a function is not structured evidence.",
                            "affected": [
                                {"package": {"ecosystem": ecosystem}, "ecosystem_specific": metadata},
                                {"package": {"ecosystem": "Other"}, "ecosystem_specific": {"symbols": ["unrelated"]}},
                            ],
                        }
                        entries.writestr(f"{i}.json", json.dumps(record))
                    for id_prefix, withdrawn in (("MAL", ""), (prefix, "2025-01-01T00:00:00Z")):
                        record = {
                            "id": f"{id_prefix}-{ecosystem}-extra",
                            "withdrawn": withdrawn,
                            "affected": [{"package": {"ecosystem": ecosystem}}],
                        }
                        entries.writestr(f"{id_prefix}-extra.json", json.dumps(record))
            raw = subprocess.check_output(command, text=True)
            self.assertEqual(raw, subprocess.check_output(command, text=True))
            report = json.loads(raw)
            self.assertEqual(report["sample_size"], 200)
            seen = set()
            for result in report["by_ecosystem"].values():
                self.assertEqual(result["eligible_records"], 50)
                self.assertEqual(len(result["archive_sha256"]), 64)
                self.assertEqual(result["coverage"]["percent_with_symbols"], 50)
                self.assertEqual(result["coverage"]["percent_with_modules"], 80)
                self.assertEqual(result["coverage"]["percent_with_any_name"], 80)
                seen.update(entry["id"] for entry in result["sample"])
            self.assertEqual(len(seen), 200)
            origins = {entry["origin"] for entry in report["by_ecosystem_and_origin"]}
            self.assertEqual(origins, {
                "Go vulnerability database", "GitHub Advisory Database", "Other feeds via OSV",
            })


if __name__ == "__main__":
    unittest.main()
