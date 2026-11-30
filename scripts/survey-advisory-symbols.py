"""Measure structured OSV symbol coverage from pinned local snapshots."""

import argparse
import hashlib
import json
import sys
from collections import defaultdict
from pathlib import Path
from zipfile import BadZipFile, ZipFile

ECOSYSTEM_FLAGS = {"Go": "go", "npm": "npm", "PyPI": "pypi", "crates.io": "crates"}
SAMPLE_PER_ECOSYSTEM = 50
SEED = "aisai-w11-symbol-coverage-v1"
MAX_RECORD_BYTES = 16 << 20


def recognized_names(value):
    return isinstance(value, list) and any(
        isinstance(name, str) and name.strip() for name in value
    )


def coverage(metadata):
    """Return presence of named routines and modules in structured fields."""
    symbols = False
    modules = False
    for fields in metadata:
        if not isinstance(fields, dict):
            continue
        symbols |= any(
            recognized_names(fields.get(name))
            for name in ("symbols", "functions", "affected_functions")
        )
        modules |= recognized_names(fields.get("modules"))
        imports = fields.get("imports")
        if not isinstance(imports, list):
            continue
        for entry in imports:
            if not isinstance(entry, dict):
                continue
            symbols |= recognized_names(entry.get("symbols"))
            path = entry.get("path")
            modules |= isinstance(path, str) and bool(path.strip())
    return symbols, modules


def origin(record_id):
    if record_id.startswith("GO-"):
        return "Go vulnerability database"
    if record_id.startswith("GHSA-"):
        return "GitHub Advisory Database"
    return "Other feeds via OSV"


def candidates(archive, ecosystem):
    found = {}
    with ZipFile(archive) as records:
        for entry in records.infolist():
            if entry.is_dir() or not entry.filename.endswith(".json"):
                continue
            if entry.file_size > MAX_RECORD_BYTES:
                raise ValueError(f"{archive}/{entry.filename} exceeds the per-record size limit")
            record = json.loads(records.read(entry))
            record_id = record.get("id")
            if not isinstance(record_id, str) or not record_id:
                raise ValueError(f"{archive}/{entry.filename} has no advisory ID")
            if record.get("withdrawn") or record_id.startswith("MAL-"):
                continue
            matching = [
                item.get("ecosystem_specific") or {}
                for item in record.get("affected", [])
                if item.get("package", {}).get("ecosystem") == ecosystem
            ]
            if not matching:
                continue
            if record_id in found:
                raise ValueError(f"{archive} contains duplicate advisory ID {record_id}")
            found[record_id] = coverage(matching)
    return found


def summary(sample):
    total = len(sample)
    symbols = sum(entry["names_symbols"] for entry in sample)
    modules = sum(entry["names_modules"] for entry in sample)
    named = sum(entry["names_symbols"] or entry["names_modules"] for entry in sample)
    return {
        "records": total,
        "symbol_records": symbols,
        "module_records": modules,
        "any_named_records": named,
        "percent_with_symbols": round(100 * symbols / total, 2),
        "percent_with_modules": round(100 * modules / total, 2),
        "percent_with_any_name": round(100 * named / total, 2),
    }


def survey(archives):
    selected = set()
    by_ecosystem = {}
    by_origin = defaultdict(list)
    for ecosystem, path in archives.items():
        eligible = candidates(path, ecosystem)
        ranked = sorted(
            eligible.keys() - selected,
            key=lambda record_id: hashlib.sha256(f"{SEED}:{ecosystem}:{record_id}".encode()).digest(),
        )
        if len(ranked) < SAMPLE_PER_ECOSYSTEM:
            raise ValueError(
                f"{ecosystem} needs {SAMPLE_PER_ECOSYSTEM} unique eligible advisories, found {len(ranked)}"
            )
        sample = []
        for record_id in ranked[:SAMPLE_PER_ECOSYSTEM]:
            symbols, modules = eligible[record_id]
            entry = {
                "id": record_id,
                "ecosystem": ecosystem,
                "origin": origin(record_id),
                "names_symbols": symbols,
                "names_modules": modules,
            }
            sample.append(entry)
            by_origin[(ecosystem, entry["origin"])].append(entry)
            selected.add(record_id)
        digest = hashlib.sha256()
        with path.open("rb") as source:
            for chunk in iter(lambda: source.read(1 << 20), b""):
                digest.update(chunk)
        by_ecosystem[ecosystem] = {
            "archive_sha256": digest.hexdigest(),
            "eligible_records": len(eligible),
            "coverage": summary(sample),
            "sample": sample,
        }
    return {
        "sample_size": len(selected),
        "seed": SEED,
        "by_ecosystem": by_ecosystem,
        "by_ecosystem_and_origin": [
            {"ecosystem": ecosystem, "origin": source, "coverage": summary(sample)}
            for (ecosystem, source), sample in sorted(by_origin.items())
        ],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for ecosystem, flag in ECOSYSTEM_FLAGS.items():
        parser.add_argument(f"--{flag}", type=Path, required=True, help=f"Official {ecosystem} all.zip")
    args = parser.parse_args()
    try:
        result = survey({ecosystem: getattr(args, flag) for ecosystem, flag in ECOSYSTEM_FLAGS.items()})
    except (OSError, BadZipFile, ValueError, KeyError, AttributeError, TypeError) as error:
        parser.exit(1, f"survey failed: {error}\n")
    json.dump(result, sys.stdout, indent=2)
    print()


if __name__ == "__main__":
    main()
