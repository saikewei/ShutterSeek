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

    def test_borderline_reference_needs_two_clear_members_from_other_photos(self):
        rows = np.zeros(6, dtype=ROW)
        rows["id"] = [1, 2, 3, 4, 5, 6]
        rows["photo"] = [1, 2, 3, 4, 2, 5]
        rows["size"] = [120, 110, 100, 90, 80, 30]
        rows["vector"][0, 0] = 1
        rows["vector"][1:3, :2] = (.72, np.sqrt(1 - .72 ** 2))
        rows["vector"][3:, :2] = (.47, np.sqrt(1 - .47 ** 2))

        labels = {match["face_id"]: match["group_id"] for match in groups(rows.tobytes())}
        self.assertEqual({i: label for i, label in labels.items() if label == 1}, {1: 1, 2: 1, 3: 1, 4: 1})
        without_coface = rows[[0, 1, 2, 3, 5]]
        self.assertNotIn(6, {match["face_id"] for match in groups(without_coface.tobytes())})

        only_one_supporter = rows[[0, 1, 3]]
        self.assertEqual(
            {match["face_id"] for match in groups(only_one_supporter.tobytes())},
            {1, 2},
        )

    def test_complementary_views_form_one_group(self):
        rows = np.zeros(5, dtype=ROW)
        rows["id"] = [1, 2, 3, 4, 5]
        rows["photo"] = [1, 2, 3, 4, 5]
        rows["size"] = [120, 110, 100, 90, 80]
        rows["vector"][0, 0] = 1
        rows["vector"][1:3, :2] = (.72, np.sqrt(1 - .72 ** 2))
        rows["vector"][3:, :2] = (.47, np.sqrt(1 - .47 ** 2))

        labels = {match["face_id"]: match["group_id"] for match in groups(rows.tobytes())}
        self.assertEqual(labels, {1: 1, 2: 1, 3: 1, 4: 1, 5: 1})

    def test_empty_and_invalid_payloads(self):
        self.assertEqual(groups(b""), [])
        with self.assertRaises(ValueError):
            groups(b"x")
        rows = np.zeros(1, dtype=ROW)
        rows["vector"][0, 0] = np.nan
        with self.assertRaises(ValueError):
            groups(rows.tobytes())
