import unittest

import numpy as np

from engine import ROW, groups


class GroupsTest(unittest.TestCase):
    def test_link_from_clear_faces_and_skip_cofaces(self):
        rows = np.zeros(7, dtype=ROW)
        rows["id"] = [1, 2, 3, 4, 5, 6, 7]
        rows["photo"] = [1, 2, 1, 3, 4, 5, 6]
        rows["size"] = [120, 100, 96, 25, 100, 95, 28]
        rows["vector"][:4, 0] = 1
        rows["vector"][2, :2] = (.95, np.sqrt(1 - .95 ** 2))
        rows["vector"][4:6, 1] = 1
        rows["vector"][6, 2] = 1
        labels = {match["face_id"]: match["group_id"] for match in groups(rows.tobytes())}
        self.assertEqual(labels, {1: 1, 2: 1, 4: 1, 5: 5, 6: 5})

    def test_empty_and_invalid_payloads(self):
        self.assertEqual(groups(b""), [])
        with self.assertRaises(ValueError):
            groups(b"x")
        rows = np.zeros(1, dtype=ROW)
        rows["vector"][0, 0] = np.nan
        with self.assertRaises(ValueError):
            groups(rows.tobytes())
