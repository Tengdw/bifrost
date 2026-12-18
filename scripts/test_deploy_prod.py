"""Exercise deployment preflight with only synthetic Compose and Docker responses."""
import contextlib
import hashlib
import io
import json
import os
from pathlib import Path
import shlex
from types import SimpleNamespace
import tempfile
import unittest
from unittest.mock import patch

import deploy_prod as deploy


OLD_ID = "sha256:" + "a" * 64
RELEASE_ID = "sha256:" + "b" * 64
RELEASE = "bifrost:prepared"
VERSION = "dfb220d"
MANIFEST = "c" * 64
MIGRATIONS = ["040.sql"]
LABELS = {deploy.VERSION_LABEL: VERSION, deploy.MIGRATIONS_LABEL: MANIFEST}


class DeployReadModeTest(unittest.TestCase):
    def exercise(self, *, mode="independent", mapping="passthrough", same_image=False, applied=MIGRATIONS,
                 stalled=False, exited=False, error=None, pull_policy=None,
                 explicit_mode=True, metadata=(RELEASE_ID, LABELS), tag_after=RELEASE_ID):
        original_dir = Path.cwd()
        original_umask = os.umask(0o077)
        previous = RELEASE if same_image else "bifrost:old"
        previous_id = RELEASE_ID if same_image else OLD_ID
        events = []
        stderr = io.StringIO()
        with tempfile.TemporaryDirectory() as directory, contextlib.ExitStack() as stack:
            stack.callback(os.chdir, original_dir)
            stack.callback(os.umask, original_umask)
            settings = Path(directory) / ".env"
            old = f"BIFROST_IMAGE={previous}\nCUSTOM=keep\n".encode()
            if explicit_mode:
                old += f"BIFROST_SNAPSHOT_READ_MODE={mode}\n".encode()
            settings.write_bytes(old)
            def output(*command, **kwargs):
                if "config" in command:
                    env = kwargs.get("env", os.environ)
                    environment = {"BIFROST_EXPECT_DATABASE": "bifrost", "DATABASE_URL_FILE": deploy.DATABASE_URL_FILE}
                    if mapping == "passthrough":
                        environment["BIFROST_SNAPSHOT_READ_MODE"] = env.get("BIFROST_SNAPSHOT_READ_MODE", mode)
                    elif mapping:
                        environment["BIFROST_SNAPSHOT_READ_MODE"] = mapping
                    app = {"image": env.get("BIFROST_IMAGE", previous), "environment": environment,
                           "volumes": [{"type": "bind", "target": deploy.DATABASE_URL_FILE,
                                        "source": "/mock/database-url", "read_only": True}]}
                    if pull_policy:
                        app["pull_policy"] = pull_policy
                    return json.dumps({"name": "bifrost", "services": {"app": app}})
                if "ls" in command or "ps" in command:
                    return "app-container"
                if "inspect" in command:
                    if "RestartCount" in command[-2]:
                        state = "exited" if exited else "running"
                        return f"{RELEASE_ID} {state} 0"
                    return f"{previous_id} running"
                self.fail(command)

            def compose(*command, **kwargs):
                if "up" in command:
                    image = kwargs["env"]["BIFROST_IMAGE"]
                    self.assertIn("--pull", command)
                    if image == RELEASE_ID:
                        self.assertIn("--force-recreate", command)
                        events.append("start")
                    else:
                        self.assertEqual(image, OLD_ID)
                        events.append("restore")
                else:
                    self.fail(command)

            def client(program, *args):
                self.assertEqual(program, "psql")
                self.assertTrue(args[-1].startswith("BEGIN READ ONLY;"))
                events.append("ledger")
                return ("\n".join(["bifrost", "readonly", *applied]) + "\n").encode()

            def verify_origin(_app, starting=None):
                events.append("origin")
                if starting and not starting():
                    raise ValueError("The requested release stopped")
                if stalled:
                    raise deploy.OriginStartupTimeout("still starting")
                return None, None

            patches = (
                patch.dict(os.environ, {"BIFROST_SNAPSHOT_READ_MODE": "legacy", "BIFROST_IMAGE": "ignored"}, clear=True),
                patch.object(deploy.shutil, "which", return_value="/mock/curl"),
                patch.object(deploy, "output", side_effect=output),
                patch.object(deploy, "run", side_effect=compose),
                patch.object(deploy.subprocess, "run", side_effect=AssertionError("unexpected external command")),
                patch.object(deploy, "image_id", side_effect=[previous_id, tag_after]),
                patch.object(deploy, "image_metadata", return_value=metadata),
                patch.object(deploy, "database_client", return_value=client),
                patch.object(deploy, "verify_origin", side_effect=verify_origin),
                patch.object(deploy, "verify_public", side_effect=lambda *_: events.append("public")),
                contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(stderr),
            )
            for mock in patches:
                stack.enter_context(mock)
            with self.assertRaisesRegex(ValueError, error) if error else contextlib.nullcontext():
                deploy.deploy(directory, RELEASE, RELEASE_ID, VERSION, MANIFEST, MIGRATIONS)
            self.assertNotIn("BIFROST_SNAPSHOT_READ_MODE", os.environ)
            expected_env = old.replace(previous.encode(), RELEASE.encode(), 1) if "start" in events and "restore" not in events else old
            self.assertEqual(settings.read_bytes(), expected_env)
            for name in ("history-reports", "backups"):
                self.assertFalse((Path(directory) / name).exists())
        return events

    def test_origin_can_start_after_twenty_seconds(self):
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

    def test_missing_or_fixed_read_mode_is_rejected_before_stopping_app(self):
        for mapping in (None, "independent"):
            with self.subTest(mapping=mapping):
                events = self.exercise(mapping=mapping, error="BIFROST_SNAPSHOT_READ_MODE")
                self.assertEqual(events, [])

    def test_rejects_missing_explicit_legacy_assignment(self):
        events = self.exercise(mode="legacy", explicit_mode=False, error="explicitly")
        self.assertEqual(events, [])

    def test_rejects_pull_or_build_policy_before_stopping_app(self):
        for policy in ("always", "build"):
            with self.subTest(policy=policy):
                events = self.exercise(pull_policy=policy, error="pull_policy")
                self.assertEqual(events, [])

    def test_checks_candidate_id_version_and_migration_labels_before_stopping(self):
        for metadata, error in (
            ((OLD_ID, LABELS), "image ID"),
            ((RELEASE_ID, dict(LABELS, **{deploy.VERSION_LABEL: "other"})), "version"),
            ((RELEASE_ID, dict(LABELS, **{deploy.MIGRATIONS_LABEL: "other"})), "migration manifest"),
        ):
            with self.subTest(error=error):
                events = self.exercise(metadata=metadata, error=error)
                self.assertEqual(events, [])

    def test_daily_release_only_checks_ledger_replaces_and_probes(self):
        for mode in ("independent", "legacy"):
            for same in (True, False):
                with self.subTest(mode=mode, same_image=same):
                    self.assertEqual(self.exercise(mode=mode, same_image=same),
                                     ["ledger", "start", "origin", "public"])

    def test_incompatible_schema_leaves_running_service_untouched(self):
        for mode in ("independent", "legacy"):
            for rows, error in (([], "Pending database migrations: 040.sql"),
                                (["039.sql"], "ledger differs"), (MIGRATIONS + ["041.sql"], "ledger differs")):
                with self.subTest(mode=mode, applied=rows):
                    self.assertEqual(self.exercise(mode=mode, applied=rows, error=error), ["ledger"])

    def test_startup_timeout_preserves_running_candidate(self):
        self.assertEqual(self.exercise(stalled=True, error="still starting"), ["ledger", "start", "origin"])

    def test_failed_startup_restores_old_image(self):
        self.assertEqual(self.exercise(exited=True, error="release stopped"),
                         ["ledger", "start", "origin", "restore", "origin"])

    def test_moved_candidate_tag_blocks_replacement(self):
        self.assertEqual(self.exercise(tag_after=OLD_ID, error="tag changed"), ["ledger"])


class DeployCandidateTest(unittest.TestCase):
    def test_manifest_hashes_sorted_names_and_file_contents(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            migrations = root / "db/migrations"
            migrations.mkdir(parents=True)
            (migrations / "040.sql").write_bytes(b"\n")
            (migrations / "001.sql").write_bytes(b"")
            (migrations / "migrate.go").write_bytes(b"ignored")
            manifest = (
                "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855  001.sql\n"
                "01ba4719c80b6fe911b091a7c05124b64eeece964e09c058ef8f9805daca546b  040.sql\n"
            )
            self.assertEqual(deploy.migration_manifest(root), (["001.sql", "040.sql"], hashlib.sha256(manifest.encode()).hexdigest()))

    def test_reuse_verifies_metadata_and_skips_build(self):
        with patch.object(deploy, "migration_manifest", return_value=(MIGRATIONS, MANIFEST)), \
             patch.object(deploy, "output", return_value="ssh://deploy@example.invalid"), \
             patch.object(deploy, "image_metadata", return_value=(RELEASE_ID, LABELS)), \
             patch.object(deploy, "run") as run:
            deploy.build_and_deploy(RELEASE, RELEASE_ID, VERSION)
            run.assert_called_once()
            self.assertEqual(run.call_args.args[0], "ssh")
            self.assertEqual(shlex.split(run.call_args.args[-1])[-5:], [RELEASE, RELEASE_ID, VERSION, MANIFEST, *MIGRATIONS])

    def test_default_build_labels_image_before_dispatching_remote(self):
        with patch.object(deploy, "migration_manifest", return_value=(MIGRATIONS, MANIFEST)), \
             patch.object(deploy, "output", return_value="ssh://deploy@example.invalid"), \
             patch.object(deploy, "image_metadata", return_value=(RELEASE_ID, LABELS)), \
             patch.object(deploy, "run") as run:
            deploy.build_and_deploy(version=VERSION)
            build, ssh = [call.args for call in run.call_args_list]
            self.assertIn(f"{deploy.VERSION_LABEL}={VERSION}", build)
            self.assertIn(f"{deploy.MIGRATIONS_LABEL}={MANIFEST}", build)
            self.assertEqual(ssh[0], "ssh")

    def test_incomplete_candidate_args_do_not_contact_docker(self):
        with patch.object(deploy, "output") as output, self.assertRaisesRegex(ValueError, "requires"):
            deploy.build_and_deploy(RELEASE)
        output.assert_not_called()
