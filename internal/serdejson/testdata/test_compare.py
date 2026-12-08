import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('compare_vectors', Path(__file__).with_name('compare.py'))
c = importlib.util.module_from_spec(spec)
spec.loader.exec_module(c)


class CompareTests(unittest.TestCase):
    def row(self, name='x', **result):
        return {'id': name, 'schema': 'test', 'result': result or {'category': 'ok'}}

    def test_missing_or_empty_cases_fail(self):
        with self.assertRaises(ValueError):
            c.compare([], [])
        self.assertTrue(c.compare([self.row()], [self.row('different')]))

    def test_duplicates_fail(self):
        with self.assertRaises(ValueError):
            c.compare([self.row(), self.row()], [self.row()])

    def test_eof_http_classification_preserves_exact_message(self):
        a = self.row(category='eof', error='EOF at line 1 column 2', path='.', line=1, column=2)
        b = self.row(category='syntax', error='EOF at line 1 column 2', path='', line=1, column=2)
        self.assertFalse(c.compare([a], [b]))
        b['result']['column'] = 3
        self.assertTrue(c.compare([a], [b]))


if __name__ == '__main__':
    unittest.main()
