"""Resolve the project schema's shared generation vocabulary offline."""
import json
from pathlib import Path

from jsonschema import Draft202012Validator
from referencing import Registry, Resource

SPEC = Path(__file__).resolve().parents[2] / "spec"
intent = json.loads((SPEC / "application/v1/application.schema.json").read_text())
project = json.loads((SPEC / "project/v2/project.schema.json").read_text())
Draft202012Validator.check_schema(project)
registry = Registry().with_resource(intent["$id"], Resource.from_contents(intent))
SCHEMA = Draft202012Validator(project, registry=registry)
