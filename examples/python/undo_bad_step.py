"""Snapshot a sandbox before a risky change, check the result, and roll the same sandbox back if it fails.

The first migration has a bug on purpose, so you see the rollback happen.
"""
from anona_compute import Sandbox
from e2b import CommandExitException

CATALOG = '[{"sku": "tea", "price": 3.5}, {"sku": "mug", "price": 12.0}]'

# A check that exits non-zero when prices are not whole cents (integers) or look absurd.
CHECK = """
import json
for item in json.load(open("/home/user/catalog.json")):
    assert isinstance(item["price"], int) and 0 < item["price"] < 100000, item
print("catalog ok")
"""

# The change to try. Both versions turn dollars into cents; the first forgets to round.
BAD_MIGRATION = """
import json
items = json.load(open("/home/user/catalog.json"))
for item in items:
    item["price"] = item["price"] * 100
json.dump(items, open("/home/user/catalog.json", "w"))
"""
GOOD_MIGRATION = BAD_MIGRATION.replace('item["price"] * 100', 'round(item["price"] * 100)')


def try_change(sbx: Sandbox, migration: str) -> bool:
    """Run a change, then the check. True if the check passed."""
    sbx.files.write("/home/user/migrate.py", migration)
    sbx.commands.run("python3 /home/user/migrate.py")
    try:
        print(sbx.commands.run("python3 /home/user/check.py").stdout.strip())
        return True
    except CommandExitException as e:  # a non-zero exit raises; the check failed
        print("check failed, exit code", e.exit_code)
        return False


with Sandbox.create("base", timeout=600) as sbx:
    sbx.files.write("/home/user/catalog.json", CATALOG)
    sbx.files.write("/home/user/check.py", CHECK)

    snap = sbx.create_snapshot(name="before-migration")  # a stored snapshot costs money until deleted
    try:
        if not try_change(sbx, BAD_MIGRATION):
            sbx.rollback(snap.snapshot_id)  # same sandbox ID, memory and disk as at the snapshot
            print("rolled back:", sbx.files.read("/home/user/catalog.json"))
            ok = try_change(sbx, GOOD_MIGRATION)  # the snapshot is not used up: try again
            print("second try passed:", ok)
    finally:
        Sandbox.delete_snapshot(snap.snapshot_id)
