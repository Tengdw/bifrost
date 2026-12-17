"""Exercise deployment preflight with only synthetic Compose and Docker responses."""
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import deploy_prod as deploy


class DeployReadModeTest(unittest.TestCase):
    def exercise(self, mode_mapping):
        original_dir = Path.cwd()
        original_umask = os.umask(0o077)
        self.addCleanup(os.umask, original_umask)
        self.addCleanup(os.chdir, original_dir)
        with tempfile.TemporaryDirectory() as directory:
            settings = Path(directory) / ".env"
            old = b"BIFROST_IMAGE=old\nBIFROST_SNAPSHOT_READ_MODE=legacy\nCUSTOM=keep\n"
            settings.write_bytes(old)

            def output(*command, **kwargs):
                if "config" in command:
                    environment = {"BIFROST_EXPECT_DATABASE": "bifrost"}
                    if mode_mapping == "passthrough":
                        env = kwargs.get("env", {})
                        environment["BIFROST_SNAPSHOT_READ_MODE"] = env.get(
                            "BIFROST_SNAPSHOT_READ_MODE", os.environ.get("BIFROST_SNAPSHOT_READ_MODE", "legacy")
                        )
                    elif mode_mapping:
                        environment["BIFROST_SNAPSHOT_READ_MODE"] = mode_mapping
                    return json.dumps({"name": "bifrost", "services": {"app": {"image": "old", "environment": environment}}})
                if "ls" in command or "ps" in command:
                    return "app-container"
                if "inspect" in command:
                    return "new-id running 0" if "RestartCount" in command[-2] else "old-id running"
                self.fail(command)

            with patch.dict(os.environ, {"BIFROST_SNAPSHOT_READ_MODE": "independent"}, clear=True), patch.object(deploy.shutil, "which", return_value="/mock/curl"), \
                 patch.object(deploy, "output", side_effect=output), patch.object(deploy, "run") as run, \
                 patch.object(deploy, "image_id", side_effect=["old-id", "new-id"]), \
                 patch.object(deploy, "database_client", return_value=(None, None)), \
                 patch.object(deploy, "backup_database") as backup, \
                 patch.object(deploy, "migration_ledger", side_effect=[[], ["040.sql"]]), \
                 patch.object(deploy, "verify_origin", return_value=(None, None)), patch.object(deploy, "verify_public"):
                if mode_mapping != "passthrough":
                    with self.assertRaisesRegex(ValueError, "BIFROST_SNAPSHOT_READ_MODE"):
                        deploy.deploy(directory, "new", ["040.sql"])
                    run.assert_not_called()
                    backup.assert_not_called()
                    self.assertEqual(settings.read_bytes(), old)
                else:
                    deploy.deploy(directory, "new", ["040.sql"])
                    self.assertNotIn("BIFROST_SNAPSHOT_READ_MODE", os.environ)
                    self.assertTrue(any("stop" in call.args for call in run.call_args_list))
                    self.assertTrue(any("up" in call.args for call in run.call_args_list))
                    self.assertEqual(settings.read_bytes(), old.replace(b"IMAGE=old", b"IMAGE=new"))

    def test_old_compose_is_rejected_before_stopping_app(self):
        self.exercise(None)

    def test_fixed_read_mode_is_rejected_before_stopping_app(self):
        self.exercise("independent")

    def test_compatible_compose_preserves_user_settings(self):
        self.exercise("passthrough")
