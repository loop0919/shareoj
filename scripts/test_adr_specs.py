import importlib.util
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location('adr_specs', Path(__file__).with_name('adr-specs.py'))
adr_specs = importlib.util.module_from_spec(spec)
spec.loader.exec_module(adr_specs)


class StatusesTest(unittest.TestCase):
    def test_reads_the_first_word_of_the_status(self):
        files = {
            '0001-a.md': '# A\n\n- 状態：Accepted（2026-11-18に公開）\n',
            '0002-b.md': '- 状態: Superseded by [ADR 0006](0006-x.md)\n',
            '0003-c.md': '# no status\n',
            'README.md': '- 状態：Accepted\n',
        }
        self.assertEqual(adr_specs.statuses(files), {'0001': 'Accepted', '0002': 'Superseded', '0003': ''})


class TagsTest(unittest.TestCase):
    def test_finds_tags_on_features_and_scenarios(self):
        self.assertEqual(adr_specs.tags(['@ADR-0023\n機能: x\n  @ADR-0024 @slow\n  シナリオ: y', '@ADR-00234']), {'0023', '0024'})


class ExemptTest(unittest.TestCase):
    def test_skips_comments_and_blank_lines(self):
        self.assertEqual(adr_specs.exempt('# header\n\n0001 slug\n0002 other # note\n'), ['0001', '0002'])


class ProblemsTest(unittest.TestCase):
    adrs = {'0001': 'Accepted', '0002': 'Accepted', '0003': 'Superseded'}

    def test_passes_when_every_accepted_adr_is_tagged_or_listed(self):
        self.assertEqual(adr_specs.problems(self.adrs, {'0001'}, ['0002']), [])

    def test_fails_on_an_accepted_adr_without_either(self):
        found = adr_specs.problems(self.adrs, {'0001'}, [])
        self.assertEqual(len(found), 1)
        self.assertIn('ADR 0002 is Accepted', found[0])

    def test_fails_on_a_tag_for_a_missing_or_superseded_adr(self):
        found = adr_specs.problems(self.adrs, {'0001', '0003', '0009'}, ['0002'])
        self.assertEqual([f.split(' names')[0] for f in found], ['@ADR-0003', '@ADR-0009'])

    def test_fails_on_a_listed_adr_that_has_a_scenario_or_is_not_accepted(self):
        found = adr_specs.problems(self.adrs, {'0001', '0002'}, ['0002', '0003'])
        self.assertTrue(any('0002 has a scenario now' in f for f in found))
        self.assertTrue(any('0003 is listed' in f and 'Superseded' in f for f in found))

    def test_fails_on_a_duplicate_line(self):
        self.assertTrue(any('listed twice' in f for f in adr_specs.problems(self.adrs, {'0001'}, ['0002', '0002'])))

    def test_the_list_only_shrinks(self):
        adrs = dict(self.adrs, **{'0004': 'Accepted'})
        # 0002 existed at the base and was not listed there: it may not join.
        found = adr_specs.problems(adrs, {'0001'}, ['0002', '0004'], before={'0001', '0002', '0003'}, listed_before=set())
        self.assertEqual(len(found), 1)
        self.assertIn('ADR 0002 existed before', found[0])
        # Removing a line, or keeping one, is fine.
        self.assertEqual(adr_specs.problems(adrs, {'0001', '0004'}, ['0002'], before=set(adrs), listed_before={'0002', '0004'}), [])


if __name__ == '__main__':
    unittest.main()
