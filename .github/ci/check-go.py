"""Verify integration test coverage in the go test -json stream."""

import json
import sys

required = {
    "github.com/kraconst/GO_server/internal/storage/postgres": {
        "TestSeedMigrationRollbackPreservesCompanyData",
        "TestAccountConstraintMigrationsScopeAndRepair",
    },
    "github.com/kraconst/GO_server/internal/search/opensearch": {
        "TestLiveHyphenatedIdentifier",
        "TestLive_EnsureIndexMapping",
        "TestLive_RussianMorphology",
        "TestLive_AccessFiltersApplyBeforeTopK",
        "TestLive_ChatAndDateFilters",
        "TestLive_UpsertAndDocumentWithoutVector",
        "TestLive_DeletedIndexIsUnavailableUntilRecreated",
    },
}

missing = {(pkg, name) for pkg, names in required.items() for name in names}
skipped = set()
with open("go-test.json", encoding="utf-8") as results:
    for line in results:
        event = json.loads(line)
        package = event.get("Package")
        if package not in required:
            continue
        test = (package, event.get("Test") or "(package)")
        if event["Action"] == "skip":
            skipped.add(test)
        elif event["Action"] == "pass":
            missing.discard(test)

for package, name in sorted(skipped):
    print(f"Skipped: {package}/{name}", file=sys.stderr)
for package, name in sorted(missing):
    print(f"Required test did not pass: {package}/{name}", file=sys.stderr)
if skipped or missing:
    sys.exit(1)
print("PostgreSQL and OpenSearch integration tests passed without skips.")
