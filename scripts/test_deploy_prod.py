"""Exercise deployment preflight with only synthetic Compose and Docker responses."""
import contextlib
import io
import json
import os
from pathlib import Path
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

import deploy_prod as deploy


class DeployReadModeTest(unittest.TestCase):
    def exercise(self, mode_mapping, *, stalled=False, exited=False):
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
                    if "RestartCount" in command[-2]:
                        return "new-id exited 0" if exited else "new-id running 0"
                    return "old-id running"
                self.fail(command)

            def verify_origin(app, starting):
                if not starting():
                    raise ValueError("The requested release stopped")
                if stalled:
                    raise deploy.OriginStartupTimeout("still starting")
                return None, None

            with patch.dict(os.environ, {"BIFROST_SNAPSHOT_READ_MODE": "independent"}, clear=True), patch.object(deploy.shutil, "which", return_value="/mock/curl"), \
                 patch.object(deploy, "output", side_effect=output), patch.object(deploy, "run") as run, \
                 patch.object(deploy, "image_id", side_effect=["old-id", "new-id"]), \
                 patch.object(deploy, "database_client", return_value=(None, None)), \
                 patch.object(deploy, "backup_database") as backup, \
                 patch.object(deploy, "migration_ledger", side_effect=[[], ["040.sql"], ["040.sql"]]), \
                 patch.object(deploy, "verify_origin", side_effect=verify_origin), patch.object(deploy, "verify_public"):
                if mode_mapping != "passthrough":
                    with self.assertRaisesRegex(ValueError, "BIFROST_SNAPSHOT_READ_MODE"):
                        deploy.deploy(directory, "new", ["040.sql"])
                    run.assert_not_called()
                    backup.assert_not_called()
                    self.assertEqual(settings.read_bytes(), old)
                else:
                    expected = self.assertRaises(ValueError) if stalled or exited else contextlib.nullcontext()
                    with expected, contextlib.redirect_stderr(io.StringIO()):
                        deploy.deploy(directory, "new", ["040.sql"])
                    self.assertNotIn("BIFROST_SNAPSHOT_READ_MODE", os.environ)
                    self.assertEqual(sum("stop" in call.args for call in run.call_args_list), 2 if exited else 1)
                    self.assertEqual(sum("up" in call.args for call in run.call_args_list), 1)
                    self.assertEqual(settings.read_bytes(), old.replace(b"IMAGE=old", b"IMAGE=new"))

    def test_origin_can_start_after_twenty_seconds_of_reconciliation(self):
        elapsed = 0.0
        requests = []

        def sleep(seconds):
            nonlocal elapsed
            elapsed += seconds

        class Connection:
            def request(self, method, path, headers):
                self.path = path
                requests.append(path)
                if elapsed < 20:
                    raise ConnectionRefusedError()

            def getresponse(self):
                if self.path == "/":
                    return SimpleNamespace(status=200, getheader=lambda _: "text/html",
                                           read=lambda: b'<script type="module" src="/assets/app.js"></script><link rel="stylesheet" href="/assets/app.css">')
                if self.path.endswith(".js"):
                    return SimpleNamespace(status=200, getheader=lambda _: "text/javascript", read=lambda: b"js")
                if self.path.endswith(".css"):
                    return SimpleNamespace(status=200, getheader=lambda _: "text/css", read=lambda: b"css")
                return SimpleNamespace(status=401, getheader=lambda _: None, read=lambda: b"")

            def close(self):
                pass

        app = {"ports": [{"target": 8080, "protocol": "tcp", "published": 8080}],
               "environment": {"BIFROST_PUBLIC_ORIGIN": "https://example.invalid"}}
        with patch.object(deploy.time, "sleep", side_effect=sleep), \
             patch.object(deploy.time, "monotonic", side_effect=lambda: elapsed), \
             patch.object(deploy.http.client, "HTTPConnection", side_effect=lambda *a, **kw: Connection()):
            self.assertEqual(deploy.verify_origin(app, lambda: True), ("https://example.invalid", {"/assets/app.js", "/assets/app.css"}))
        self.assertIn("/api/v1/capabilities", requests)

    def test_old_compose_is_rejected_before_stopping_app(self):
        self.exercise(None)

    def test_fixed_read_mode_is_rejected_before_stopping_app(self):
        self.exercise("independent")

    def test_compatible_compose_preserves_user_settings(self):
        self.exercise("passthrough")

    def test_startup_timeout_preserves_running_release_after_migration(self):
        self.exercise("passthrough", stalled=True)

    def test_exited_release_is_stopped_after_migration_without_restoring_old_image(self):
        self.exercise("passthrough", exited=True)
