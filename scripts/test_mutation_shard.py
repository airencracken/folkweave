#!/usr/bin/env python3
"""Check scripts/mutation-shard.sh and the CI jobs that use it."""
from pathlib import Path
import re
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]
SHARD = ROOT / "scripts" / "mutation-shard.sh"


def shard(*args):
    result = subprocess.run(["sh", str(SHARD), *args], capture_output=True, text=True, check=False)
    return result.stdout, result.returncode


class MutationShardTest(unittest.TestCase):
    def test_shards_partition_the_tables(self):
        tables = ["a.json", "b.json", "c.json", "d.json", "e.json", "f.json", "g.json"]
        for count in range(1, len(tables) + 1):
            listed = []
            for index in range(count):
                out, status = shard("{}/{}".format(index, count), *tables)
                self.assertEqual(status, 0, (index, count))
                part = out.split()
                self.assertEqual(part, sorted(part))
                listed.extend(part)
            self.assertEqual(sorted(listed), tables, count)

    def test_adversarial_shards_are_refused(self):
        for spec in ("1/1", "2/1", "-1/2", "1", "/", "/2", "1/", "a/b", "0/0", "00/2", "0/02", "0/2/3",
                     " 0/2", "0/2 ", "0x1/2", "١/2", "1/100", "$(id)/2", "*/2", ""):
            with self.subTest(spec=spec):
                self.assertEqual(shard(spec, "a.json", "b.json"), ("", 2))
        self.assertEqual(shard("2/3", "a.json", "b.json"), ("", 1))
        self.assertEqual(shard("0/1"), ("", 1))

    def test_ci_runs_every_shard_of_every_table(self):
        workflow = (ROOT / ".github" / "workflows" / "ci.yml").read_text(encoding="utf-8")
        matrix = re.search(r"^\s+shard: \[([0-9, ]+)\]\n\s+shards: \[([0-9]+)\]$", workflow, re.M)
        self.assertIsNotNone(matrix, "ci.yml has no mutation shard matrix")
        count = int(matrix[2])
        self.assertEqual([int(x) for x in matrix[1].split(",")], list(range(count)))
        self.assertIn('sh scripts/mutation-shard.sh "${{ matrix.shard }}/${{ matrix.shards }}" mutations/*.json',
                      workflow)
        # Every table make test-mutations runs is in mutations/, which CI shards.
        makefile = (ROOT / "Makefile").read_text(encoding="utf-8")
        listed = re.search(r"^test-mutations:\n\t(.*)$", makefile, re.M)
        self.assertIsNotNone(listed)
        tables = re.findall(r"mutations/[\w-]+\.json", listed[1])
        for table in tables:
            self.assertTrue((ROOT / table).is_file(), table)
        # And make test-mutations runs every table CI shards, so neither
        # forgets one the other runs.
        self.assertEqual(sorted(tables), sorted(f"mutations/{path.name}" for path in (ROOT / "mutations").glob("*.json")))
        self.assertEqual(len(tables), len(set(tables)), "a table is listed twice")

    def test_check_covers_every_mutation_anchor(self):
        makefile = (ROOT / "Makefile").read_text(encoding="utf-8")
        self.assertRegex(makefile, r"(?m)^check: test-mutation-anchors ")
        self.assertIn("test-mutation-anchors:\n\tpython3 scripts/comfy.py mutate --check mutations/*.json\n", makefile)


if __name__ == "__main__":
    unittest.main()
