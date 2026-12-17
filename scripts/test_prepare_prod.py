"""The candidate builder never calls the deployment or production database entrypoints."""
import contextlib
import io
import json
import unittest
from unittest.mock import patch

import prepare_prod as prep


class PrepareTest(unittest.TestCase):
    def test_dirty_tree_rejected_before_docker(self):
        with patch.object(prep.release, "output", return_value=" M Dockerfile"), \
                patch.object(prep.release, "run") as run:
            with self.assertRaises(ValueError):
                prep.prepare()
            run.assert_not_called()

    def test_rehearsal_pins_id_and_rechecks_tag(self):
        revision, manifest, image = "1" * 40, "2" * 64, "sha256:" + "3" * 64
        labels = {prep.release.VERSION_LABEL: revision, prep.release.MIGRATIONS_LABEL: manifest}
        for moved in (False, True):
            output = io.StringIO()
            after = "sha256:" + "4" * 64 if moved else image
            with self.subTest(moved=moved), contextlib.redirect_stdout(output), \
                    patch.object(prep.release, "output", side_effect=["", revision]), \
                    patch.object(prep.release, "migration_manifest", return_value=([], manifest)), \
                    patch.object(prep.subprocess, "check_output", return_value=b"archive") as archive, \
                    patch.object(prep.subprocess, "run") as extract, \
                    patch.object(prep.release, "run") as run, \
                    patch.object(prep.release, "image_metadata", side_effect=[(image, labels), (after, labels)]), \
                    patch.object(prep, "rehearse") as rehearse:
                if moved:
                    with self.assertRaises(ValueError):
                        prep.prepare()
                    self.assertEqual(output.getvalue(), "")
                else:
                    prep.prepare()
                    self.assertEqual(json.loads(output.getvalue())["imageId"], image)
                self.assertIn("archive", archive.call_args.args[0])
                self.assertIn(revision, archive.call_args.args[0])
                run.assert_called_once()
                self.assertEqual(run.call_args.args[3], "build")
                extract.assert_called_once_with(["tar", "-xf", "-", "-C", run.call_args.args[-1]],
                                                input=b"archive", check=True)
                rehearse.assert_called_once_with(run.call_args.args[2], image)
