"""Write model_json_schema() of the named actions and events of a fixture
module, the fixtures voqalize.JSONSchema's parity test compares Go's schemas
with (schema_test.go; regenerate with PARITY_PYTHON and
PARITY_WRITE_RESULTS=1).

    python schema.py <module> <Class>...
"""

import importlib
import json
import sys

module = importlib.import_module(sys.argv[1])
print(json.dumps({name: getattr(module, name).model_json_schema() for name in sys.argv[2:]}, indent=1))
