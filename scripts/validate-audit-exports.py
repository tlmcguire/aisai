"""Validate generated audit exports with the published JSON Schemas."""
import argparse
import json
import sys
from pathlib import Path
from urllib.request import urlopen

from jsonschema import Draft4Validator, Draft7Validator
from referencing import Registry, Resource
from referencing.jsonschema import DRAFT7

CYCLONEDX_ORIGIN = "https://cyclonedx.org/schema/"
CYCLONEDX_FILES = ("bom-1.6.schema.json", "spdx.schema.json", "jsf-0.82.schema.json")
SARIF_SCHEMA = (
    "https://docs.oasis-open.org/sarif/sarif/v2.1.0/errata01/os/schemas/"
    "sarif-schema-2.1.0.json"
)


def read_schema(url, source):
    if source is not None:
        return json.loads((source / url.rsplit("/", 1)[-1]).read_text(encoding="utf-8"))
    with urlopen(url, timeout=30) as response:
        return json.load(response)


def validate(path, schema, validator_type, registry):
    result = json.loads(path.read_text(encoding="utf-8"))
    validator = validator_type(
        schema, registry=registry, format_checker=validator_type.FORMAT_CHECKER
    )
    errors = list(validator.iter_errors(result))
    for error in errors:
        print(f"{path.name}{error.json_path[1:]}: {error.message}", file=sys.stderr)
    if errors:
        raise SystemExit(1)


def main(output, source):
    cyclone_schemas = {
        name: read_schema(CYCLONEDX_ORIGIN + name, source) for name in CYCLONEDX_FILES
    }
    registry = Registry()
    for name, schema in cyclone_schemas.items():
        resource = Resource.from_contents(schema, default_specification=DRAFT7)
        for origin in (CYCLONEDX_ORIGIN, CYCLONEDX_ORIGIN.replace("https://", "http://")):
            registry = registry.with_resource(origin + name, resource)
    validate(output / "audit.cdx.json", cyclone_schemas[CYCLONEDX_FILES[0]], Draft7Validator, registry)
    validate(output / "audit.sarif", read_schema(SARIF_SCHEMA, source), Draft4Validator, Registry())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="directory containing the generated exports")
    parser.add_argument("--schema-dir", type=Path, help="use local copies of the published schemas")
    args = parser.parse_args()
    main(args.output, args.schema_dir)
