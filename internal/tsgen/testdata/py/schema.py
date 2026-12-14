"""Write model_json_schema() of every action and event in screen.actions, the
fixture voqalize.JSONSchema's parity test compares Go's schemas with
(schema_test.go; regenerate with PARITY_PYTHON and PARITY_WRITE_RESULTS=1)."""

import json

from screen.actions import Dismiss, FilterChanged, OpenURL, Ping, RowPicked, ShowTable

print(json.dumps({m.__name__: m.model_json_schema() for m in (ShowTable, Dismiss, OpenURL, RowPicked, FilterChanged, Ping)}, indent=1))
