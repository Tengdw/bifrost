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
SUMMARY = dict.fromkeys(deploy.VERIFY_COUNTERS, 0)


def records(*rows):
    return "".join(json.dumps(row) + "\n" for row in rows).encode()


class DeployReadModeTest(unittest.TestCase):
    def exercise(self, *, mode="independent", mapping="passthrough", same_image=False, pending=True,
                 stalled=False, exited=False, history_fault=None, error=None, pull_policy=None,
                 explicit_mode=True, backup_error=None, metadata=(RELEASE_ID, LABELS),
                 report_mode=None, tag_after=RELEASE_ID):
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
            report_dir = Path(directory) / "history-reports"
            if report_mode:
                report_dir.mkdir()
                report_dir.chmod(report_mode)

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
                if "stop" in command:
                    self.assertEqual(command, (*deploy.COMPOSE, *deploy.STOP))
                    events.append("stop")
                elif "run" in command:
                    self.assertEqual(command, (*deploy.COMPOSE, *deploy.COMPOSE_RUN, "app", "-mode", "readonly", "-migrate"))
                    self.assertNotIn("--pull", command)
                    self.assertEqual(kwargs["env"]["BIFROST_IMAGE"], RELEASE_ID)
                    events.append("schema")
                elif "up" in command:
                    image = kwargs["env"]["BIFROST_IMAGE"]
                    self.assertIn("--pull", command)
                    if image == RELEASE_ID:
                        self.assertIn("--force-recreate", command)
                        events.append("start")
                    else:
                        self.assertEqual(image, OLD_ID)
                        events.append("restore")
                elif command == (*deploy.DOCKER, "start", "app-container"):
                    events.append("restore")
                else:
                    self.fail(command)

            def history(command, **kwargs):
                expected_command = (*deploy.COMPOSE, *deploy.COMPOSE_RUN, "--entrypoint", "/app/bifrost-history", "app")
                self.assertEqual(command[:-3], expected_command)
                self.assertNotIn("--pull", command)
                self.assertEqual(command[-2:], ("-all", "-summary-only"))
                self.assertEqual(kwargs["env"]["BIFROST_IMAGE"], RELEASE_ID)
                self.assertNotIn("BIFROST_HISTORY_DATABASE_URL", kwargs["env"])
                self.assertEqual(kwargs["stderr"], deploy.subprocess.DEVNULL)
                step = "rerun" if command[-3] == "migrate" and "migrate" in events else command[-3]
                events.append(step)
                data = {
                    "migrate": records({"convertedBatches": 1}),
                    "rerun": records({"convertedBatches": 0}),
                    "verify": records(dict(SUMMARY, batches=1, unknownQuotes=1, findings={"quote_basis_unknown": 1})),
                }[step]
                status = 0
                if history_fault and step == history_fault[0]:
                    status, data = history_fault[1:]
                kwargs["stdout"].write(data)
                return SimpleNamespace(returncode=status)

            def ledger(_):
                events.append("ledger")
                return [] if pending and "schema" not in events else MIGRATIONS

            def backup(_client, _verify, _attempt):
                events.append("backup")
                if backup_error:
                    raise backup_error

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
                patch.object(deploy.subprocess, "run", side_effect=history),
                patch.object(deploy, "image_id", side_effect=[previous_id, tag_after]),
                patch.object(deploy, "image_metadata", return_value=metadata),
                patch.object(deploy, "database_client", return_value=(None, None)),
                patch.object(deploy, "backup_database", side_effect=backup),
                patch.object(deploy, "migration_ledger", side_effect=ledger),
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
            reports = list(report_dir.glob("*.jsonl"))
            report = []
            if reports:
                self.assertEqual(len(reports), 1)
                self.assertEqual(report_dir.stat().st_mode & 0o777, 0o700)
                self.assertEqual(reports[0].stat().st_mode & 0o777, 0o600)
                report_text = reports[0].read_text()
                for private in ("private-batch-id", "private-account-id", "private-amount", "private-dsn"):
                    self.assertNotIn(private, report_text + stderr.getvalue())
                report = [json.loads(line) for line in report_text.splitlines()]
        return events, report, stderr.getvalue()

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

    def test_missing_or_fixed_read_mode_is_rejected_before_stopping_app(self):
        for mapping in (None, "independent"):
            with self.subTest(mapping=mapping):
                events, report, _ = self.exercise(mapping=mapping, error="BIFROST_SNAPSHOT_READ_MODE")
                self.assertEqual((events, report), ([], []))

    def test_rejects_missing_explicit_legacy_assignment(self):
        events, _, _ = self.exercise(mode="legacy", explicit_mode=False, error="explicitly")
        self.assertEqual(events, [])

    def test_rejects_pull_or_build_policy_before_stopping_app(self):
        for policy in ("always", "build"):
            with self.subTest(policy=policy):
                events, _, _ = self.exercise(pull_policy=policy, error="pull_policy")
                self.assertEqual(events, [])

    def test_checks_candidate_id_version_and_migration_labels_before_stopping(self):
        for metadata, error in (
            ((OLD_ID, LABELS), "image ID"),
            ((RELEASE_ID, dict(LABELS, **{deploy.VERSION_LABEL: "other"})), "version"),
            ((RELEASE_ID, dict(LABELS, **{deploy.MIGRATIONS_LABEL: "other"})), "migration manifest"),
        ):
            with self.subTest(error=error):
                events, _, _ = self.exercise(metadata=metadata, error=error)
                self.assertEqual(events, [])

    def test_runs_gate_after_backup_and_schema_migration_and_before_start(self):
        events, report, _ = self.exercise()
        self.assertEqual(events, ["ledger", "stop", "backup", "schema", "ledger", "migrate", "rerun", "verify", "start", "origin", "public"])
        self.assertEqual([step["step"] for step in report], ["migrate", "rerun", "verify"])
        self.assertEqual(report[-1]["findings"], {"quote_basis_unknown": 1})

    def test_explicit_legacy_skips_history(self):
        events, report, _ = self.exercise(mode="legacy")
        self.assertEqual(events, ["ledger", "stop", "backup", "schema", "ledger", "start", "origin", "public"])
        self.assertEqual(report, [])

    def test_independent_runs_gate_for_same_image_with_current_schema(self):
        events, report, _ = self.exercise(same_image=True, pending=False)
        self.assertEqual(events, ["ledger", "stop", "backup", "migrate", "rerun", "verify", "start", "origin", "public"])
        self.assertEqual(len(report), 3)

    def test_failed_backup_prevents_history_and_restores_prior_service(self):
        events, report, _ = self.exercise(backup_error=ValueError("invalid backup"), error="invalid backup")
        self.assertEqual(events, ["ledger", "stop", "backup", "restore", "origin"])
        self.assertEqual(report, [])

    def test_report_create_failure_before_stop(self):
        with patch.object(deploy, "open_history_report", side_effect=ValueError("cannot create report")):
            events, _, _ = self.exercise(error="cannot create report")
        self.assertEqual(events, ["ledger"])

    def test_output_file_failure_before_stop(self):
        with patch.object(deploy.tempfile, "TemporaryFile", side_effect=OSError(28, "disk full")):
            events, _, _ = self.exercise(pending=False, error="Cannot reserve history output files")
        self.assertEqual(events, ["ledger"])

    def test_report_directory_requires_mode_0700(self):
        events, report, _ = self.exercise(report_mode=0o755, pending=False, error="mode 0700")
        self.assertEqual(events, ["ledger"])
        self.assertEqual(report, [])

    def test_history_failure_does_not_start_either_image(self):
        differences = records(dict(SUMMARY, batches=1, differences=1, findings={"observed_amount_mismatch": 1}))
        pending = records(dict(SUMMARY, batches=1, pending=1, findings={"batch_pending": 1}))
        for step, status, data, error in (
            ("migrate", 1, b"private-dsn\n", "valid summary"),
            ("rerun", 0, records({"convertedBatches": 1}), "converted additional"),
            ("verify", 0, b'{"pending": 0, "differences": 0}\n', "valid summary"),
            ("verify", 0, differences, "pending batches or differences"),
            ("verify", 0, pending, "pending batches or differences"),
            ("verify", 3, differences, "exited with status 3"),
        ):
            with self.subTest(step=step, status=status, error=error):
                events, report, stderr = self.exercise(pending=False, history_fault=(step, status, data), error=error)
                self.assertEqual(events, ["ledger", "stop", "backup", *[row["step"] for row in report]])
                self.assertEqual((report[-1]["step"], report[-1]["exitCode"]), (step, status))
                self.assertIn("BIFROST_SNAPSHOT_READ_MODE=legacy", stderr)
                self.assertIn(RELEASE_ID, stderr)

    def test_report_parser_rejects_malformed_summary(self):
        for action, data in (
            ("migrate", b'{"convertedBatches":1,"convertedBatches":0}\n'),
            ("migrate", records({"convertedBatches": False})),
            ("migrate", records({"convertedBatches": -1})),
            ("migrate", records({"convertedBatches": 0}, {"convertedBatches": 0})),
            ("migrate", records({"convertedBatches": 0.0})),
            ("migrate", records({"batchId": "batch", "targetAt": "time"}, {"convertedBatches": 0})),
            ("verify", records({"code": "quote_conflict"}, SUMMARY)),
            ("verify", records(dict(SUMMARY, findings={"quote_conflict": 1}))),
            ("verify", records(dict(SUMMARY, findings={"private-amount": 1}))),
            ("verify", records(dict(SUMMARY, unexpected=0))),
            ("verify", records(SUMMARY) + b"\n"),
        ):
            with self.subTest(action=action, data=data), self.assertRaises(ValueError):
                deploy.history_summary(io.BytesIO(data), action)

    def test_startup_timeout_preserves_running_candidate(self):
        events, _, stderr = self.exercise(stalled=True, error="still starting")
        self.assertEqual(events[-3:], ["verify", "start", "origin"])
        self.assertIn("Same-version legacy recovery", stderr)

    def test_failed_startup_after_history_stops_candidate_without_restoring_old_image(self):
        events, _, stderr = self.exercise(exited=True, pending=False, error="release stopped")
        self.assertEqual(events[-4:], ["verify", "start", "origin", "stop"])
        self.assertNotIn("restore", events)
        self.assertIn("Same-version legacy recovery", stderr)

    def test_moved_candidate_tag_blocks_start_after_history(self):
        events, _, stderr = self.exercise(tag_after=OLD_ID, error="tag changed")
        self.assertEqual(events[-1], "verify")
        self.assertIn("Same-version legacy recovery", stderr)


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
