#!/usr/bin/env python3
"""Check that the parallel CI jobs together run every mutation and race test."""
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]


class MutationShardTest(unittest.TestCase):
    def test_ci_runs_every_shard_of_every_table(self):
        workflow = (ROOT / ".github" / "workflows" / "ci.yml").read_text(encoding="utf-8")
        matrix = re.search(r"^\s+shard: \[([0-9, ]+)\]\n\s+shards: \[([0-9]+)\]$", workflow, re.M)
        self.assertIsNotNone(matrix, "ci.yml has no mutation shard matrix")
        count = int(matrix[2])
        self.assertEqual([int(x) for x in matrix[1].split(",")], list(range(count)))
        self.assertIn('comfy.py mutate --shard "${{ matrix.shard }}/${{ matrix.shards }}" mutations/*.json || exit 1',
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


    def test_ci_runs_every_race_part(self):
        workflow = (ROOT / ".github" / "workflows" / "ci.yml").read_text(encoding="utf-8")
        matrix = re.search(r"^\s+part: \[([0-9, ]+)\]\n\s+parts: \[([0-9]+)\]$", workflow, re.M)
        self.assertIsNotNone(matrix)
        self.assertEqual([int(x) for x in matrix[1].split(",")], list(range(int(matrix[2]))))
        self.assertIn('make test-race RACE_SHARD="${{ matrix.part }}/${{ matrix.parts }}" || exit 1', workflow)
        # A new machine has no modules, and the race tool comes from one of them.
        job = re.search(r"^  race:\n(?:    .*\n|\n)+", workflow, re.M)[0]
        self.assertIn("run: go mod download || exit 1", job[:job.index("make test-race")])


if __name__ == "__main__":
    unittest.main()
