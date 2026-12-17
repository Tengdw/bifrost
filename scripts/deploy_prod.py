"""Build the current checkout and update an existing SSH Docker deployment."""

import argparse
from collections import Counter
from datetime import datetime, timezone
import fcntl
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import stat
import subprocess
import sys
import tempfile
import time
from urllib.parse import unquote, urlsplit


ROOT = Path(__file__).resolve().parents[1] if __file__ != "<stdin>" else None
POSTGRES_IMAGE = "postgres:18-alpine"
DOCKER = ("docker", "--context", "default")
COMPOSE = (*DOCKER, "compose", "--env-file", ".env")
START = ("up", "-d", "--no-build", "--no-deps", "--pull", "never", "app")
STOP = ("stop", "--timeout", "20", "app")
COMPOSE_RUN = ("run", "--rm", "-T", "--no-deps")
VERSION_LABEL = "org.opencontainers.image.version"
MIGRATIONS_LABEL = "io.bifrost.migrations.sha256"
DATABASE_URL_FILE = "/run/bifrost/database-url"


def run(*command, **kwargs):
    return subprocess.run(command, check=True, **kwargs)


def output(*command, **kwargs):
    return run(*command, stdout=subprocess.PIPE, **kwargs).stdout.decode().strip()


def image_id(image):
    return output(*DOCKER, "image", "inspect", "--format", "{{.Id}}", image)


def database_mount(app):
    mounts = [mount for mount in app["volumes"] if mount["target"] == DATABASE_URL_FILE]
    if len(mounts) != 1 or mounts[0]["type"] != "bind" or not mounts[0].get("read_only"):
        raise ValueError("Expected a read-only database URL file mount")
    return mounts[0]["source"]


def database_client(app, container):
    uri = urlsplit(Path(database_mount(app)).read_text().strip())
    if (uri.scheme not in ("postgres", "postgresql") or uri.path != "/bifrost"
            or not uri.hostname or uri.query or uri.fragment):
        raise ValueError("Expected the production bifrost database URL from the deployment configuration")
    username, password = unquote(uri.username or ""), unquote(uri.password or "")
    if not username or not password or any(char in username + password for char in "\r\n"):
        raise ValueError("The database URL cannot be represented in a PostgreSQL password file")
    port = str(uri.port or 5432)
    fields = (uri.hostname, port, "bifrost", username, password)
    password_line = ":".join(part.replace("\\", "\\\\").replace(":", "\\:") for part in fields) + "\n"
    connection = ("-h", uri.hostname, "-p", port, "-d", "bifrost", "-U", username, "-w")
    private_tools = Path("tools/postgres18").resolve()
    bin_dir = private_tools / "usr/lib/postgresql/18/bin"
    if all(os.access(bin_dir / program, os.X_OK) for program in ("psql", "pg_dump", "pg_restore")):
        environment = dict(PATH=os.defpath, PGSSLMODE="require", PGCONNECT_TIMEOUT="8",
                           LD_LIBRARY_PATH=str(private_tools / "usr/lib/x86_64-linux-gnu"))

        def client(program, *args, stdout=subprocess.PIPE, timeout=20):
            with tempfile.NamedTemporaryFile(mode="w", dir=private_tools, prefix=".pgpass-") as f:
                f.write(password_line)
                f.flush()
                return run(bin_dir / program, *connection, *args, env=dict(environment, PGPASSFILE=f.name),
                           stdout=stdout, timeout=timeout).stdout

        def verify_archive(path):
            run(bin_dir / "pg_restore", "--exit-on-error", "--file=/dev/null", path, env=environment, timeout=90)

        return client, verify_archive

    networks = json.loads(output(*DOCKER, "inspect", "--format", "{{json .NetworkSettings.Networks}}", container))
    if len(networks) != 1:
        raise ValueError("Expected one application network for the PostgreSQL backup client")
    result = subprocess.run((*DOCKER, "image", "inspect", POSTGRES_IMAGE), stdout=subprocess.DEVNULL,
                            stderr=subprocess.DEVNULL)
    if result.returncode:
        run(*DOCKER, "pull", POSTGRES_IMAGE, timeout=90)
    command = (*DOCKER, "run", "--rm", "-i", "--pull", "never", "--network", next(iter(networks)),
               "--read-only", "--cap-drop", "ALL", "--tmpfs", "/tmp:rw,noexec,nosuid,size=1m",
               "-e", "PGSSLMODE=require", "-e", "PGCONNECT_TIMEOUT=8", "--entrypoint", "/bin/sh",
               POSTGRES_IMAGE, "-ec", 'umask 077; cat > /tmp/pgpass; export PGPASSFILE=/tmp/pgpass; exec "$@"',
               "sh")
    def client(program, *args, stdout=subprocess.PIPE, timeout=20):
        result = run(*command, program, *connection, *args, input=password_line.encode(), stdout=stdout, timeout=timeout)
        return result.stdout

    def verify_archive(path):
        with path.open("rb") as archive:
            run(*DOCKER, "run", "--rm", "-i", "--pull", "never", "--network", "none", "--read-only",
                "--entrypoint", "pg_restore", POSTGRES_IMAGE, "--exit-on-error", "--file=/dev/null",
                stdin=archive, timeout=90)

    return client, verify_archive


def migration_ledger(client):
    sql = ("BEGIN READ ONLY; SELECT current_database(); "
           "SELECT mode FROM bifrost.workspace_config WHERE singleton; "
           "SELECT name FROM bifrost.schema_migrations ORDER BY name; COMMIT")
    rows = client("psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-c", sql).decode().splitlines()
    if rows[:2] != ["bifrost", "readonly"]:
        raise ValueError("The database is not the production readonly Bifrost workspace")
    return rows[2:]


def backup_database(client, verify_archive, attempt):
    directory = Path("backups").resolve()
    directory.mkdir(mode=0o700, exist_ok=True)
    if directory.stat().st_mode & 0o077:
        raise ValueError("The production backup directory must be private")
    path = directory / f"bifrost-before-{attempt}.dump"
    with tempfile.NamedTemporaryFile(dir=directory, prefix=".bifrost-", suffix=".partial", delete=False) as f:
        partial = Path(f.name)
        try:
            client("pg_dump", "--format=custom", stdout=f, timeout=120)
            f.flush()
            os.fsync(f.fileno())
            verify_archive(partial)
            os.replace(partial, path)
        finally:
            partial.unlink(missing_ok=True)
    print(f"Verified production backup {path}", flush=True)


def frontend_assets(page):
    assets = {path.decode() for path in re.findall(rb'["\'](/assets/[A-Za-z0-9_.-]+\.(?:js|css))["\']', page)}
    if {path.rsplit(".", 1)[1] for path in assets} != {"js", "css"}:
        raise ValueError("The page is missing embedded JavaScript or CSS")
    return assets


def asset_type_matches(path, content_type):
    kind = (content_type or "").split(";", 1)[0].strip().lower()
    if path.endswith(".css"):
        return kind == "text/css"
    return kind in ("application/javascript", "text/javascript")


ORIGIN_STARTUP_TIMEOUT = 15 * 60


class OriginStartupTimeout(ValueError):
    pass


def verify_origin(app, starting=None):
    ports = [port for port in app["ports"] if port["target"] == 8080 and port["protocol"] == "tcp"]
    if len(ports) != 1:
        raise ValueError("Expected one published HTTP port for the application")
    port = ports[0]
    host = port.get("host_ip", "0.0.0.0")
    host = "127.0.0.1" if host in ("0.0.0.0", "") else "::1" if host == "::" else host
    origin = app["environment"]["BIFROST_PUBLIC_ORIGIN"]
    authority = urlsplit(origin).netloc.lower().removesuffix(":443")

    def get(path):
        connection = http.client.HTTPConnection(host, int(port["published"]), timeout=3)
        try:
            connection.request("GET", path, headers={"Host": authority})
            response = connection.getresponse()
            return response.status, response.getheader("Content-Type"), response.read()
        finally:
            connection.close()

    deadline = time.monotonic() + ORIGIN_STARTUP_TIMEOUT
    while True:
        try:
            status, content_type, page = get("/")
            if status == 200 and (content_type or "").startswith("text/html"):
                break
        except (OSError, http.client.HTTPException):
            pass
        if starting is not None and not starting():
            raise ValueError("The requested release stopped or restarted before its origin became ready")
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise OriginStartupTimeout("The application origin did not become ready within 15 minutes")
        time.sleep(min(0.5, remaining))
    assets = frontend_assets(page)
    for path in assets:
        status, content_type, body = get(path)
        if status != 200 or not body or not asset_type_matches(path, content_type):
            raise ValueError(f"Origin did not serve {path}")
    if get("/api/v1/capabilities")[0] != 401:
        raise ValueError("The origin did not enforce API authentication")
    return origin, assets


def verify_public(origin, assets):
    if urlsplit(origin).scheme != "https":
        raise ValueError("Expected an HTTPS production origin")

    def get(path):
        response = run("curl", "--fail", "--silent", "--show-error", "--retry", "1", "--max-time", "10",
                       "--header", "Cache-Control: no-cache", "--write-out", "\n%{http_code}\n%{content_type}",
                       origin + path, stdout=subprocess.PIPE).stdout
        body, status, content_type = response.rsplit(b"\n", 2)
        return status, content_type.decode(), body

    status, content_type, page = get("/")
    if status != b"200" or not content_type.startswith("text/html") or frontend_assets(page) != assets:
        raise ValueError("The public page does not reference the active release assets")
    for path in sorted(assets):
        status, content_type, body = get(path)
        if status != b"200" or not body or not asset_type_matches(path, content_type):
            raise ValueError(f"The public site did not serve {path}")
    print("Verified public HTTPS page and release assets", flush=True)


def save_env(content):
    settings = Path(".env")
    with tempfile.NamedTemporaryFile(dir=".", prefix=".env.", delete=False) as f:
        path = Path(f.name)
        try:
            f.write(content)
            f.flush()
            os.fsync(f.fileno())
            os.replace(path, settings)
        finally:
            path.unlink(missing_ok=True)


VERIFY_COUNTERS = frozenset(("batches", "pending", "attempts", "confirmations", "quotedItems",
                             "unknownQuotes", "unobservedScopes", "manualEstimates", "differences"))
FINDING_COUNTER = {
    "batch_pending": "pending",
    "quote_basis_unknown": "unknownQuotes",
    "scope_unobserved": "unobservedScopes",
    **dict.fromkeys(("batch_scope_mismatch", "attempt_mismatch", "quantity_or_facts_mismatch",
                     "quote_market_time_unverified", "quote_failure_missing", "quote_missing",
                     "quote_conflict", "observed_amount_mismatch"), "differences"),
}


def unique_json_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("Duplicate history report field")
        result[key] = value
    return result


def history_summary(raw, action):
    required = {"convertedBatches"} if action == "migrate" else VERIFY_COUNTERS
    summary = None
    migrated = 0
    findings = Counter()
    for line in raw:
        record = json.loads(line, object_pairs_hook=unique_json_object)
        if summary is not None or not isinstance(record, dict):
            raise ValueError("Expected the history summary on the final line")
        if record.keys() == required:
            if any(type(value) is not int or value < 0 for value in record.values()):
                raise ValueError("Expected nonnegative integer history counters")
            summary = record
        elif action == "migrate" and record.keys() == {"batchId", "targetAt"}:
            if not all(isinstance(value, str) and value for value in record.values()):
                raise ValueError("Invalid migrated batch record")
            migrated += 1
        elif action == "verify" and isinstance(record.get("code"), str) and record["code"] in FINDING_COUNTER:
            findings[record["code"]] += 1
        else:
            raise ValueError("Unrecognized history report record")
    if summary is None:
        raise ValueError("Missing history summary")
    if action == "migrate":
        if summary["convertedBatches"] != migrated:
            raise ValueError("Migrated batch records do not match the summary")
    else:
        counts = Counter()
        for code, count in findings.items():
            counts[FINDING_COUNTER[code]] += count
        if any(summary[key] != counts[key] for key in set(FINDING_COUNTER.values())):
            raise ValueError("History findings do not match the summary")
    return summary, dict(findings)


def history_report_path(attempt):
    directory = Path("history-reports")
    directory.mkdir(mode=0o700, exist_ok=True)
    if directory.is_symlink() or stat.S_IMODE(directory.stat().st_mode) != 0o700:
        raise ValueError("The history report directory must have mode 0700 and cannot be a symlink")
    if not os.access(directory, os.W_OK | os.X_OK):
        raise ValueError("The history report directory must be writable by the deployment user")
    return directory / f"history-{attempt}.jsonl"


def open_history_report(path):
    report = open(path, "x", encoding="utf-8", opener=lambda name, flags: os.open(name, flags, 0o600))
    print(f"History deployment report {path.resolve()}", flush=True)
    return report


def run_history_gate(report, release_env):
    for step, action in (("migrate", "migrate"), ("rerun", "migrate"), ("verify", "verify")):
        result = {"step": step}
        try:
            with tempfile.TemporaryFile() as raw:
                process = subprocess.run((*COMPOSE, *COMPOSE_RUN, "--entrypoint", "/app/bifrost-history",
                                          "app", action, "-all"), env=release_env, stdout=raw,
                                         stderr=subprocess.DEVNULL, check=False)
                result["exitCode"] = process.returncode
                raw.seek(0)
                try:
                    result["summary"], result["findings"] = history_summary(raw, action)
                except (ValueError, RecursionError):
                    result["error"] = "invalid_summary"
                    raise ValueError(f"History {step} failed to produce a valid summary (exit {process.returncode})") from None
                if process.returncode:
                    raise ValueError(f"History {step} exited with status {process.returncode}")
                summary = result["summary"]
                if step == "rerun" and summary["convertedBatches"] != 0:
                    raise ValueError("History migration rerun converted additional batches")
                if step == "verify" and (summary["pending"] or summary["differences"]):
                    raise ValueError("History verification found pending batches or differences")
        except (OSError, KeyboardInterrupt):
            result["error"] = "interrupted_or_unavailable"
            raise
        finally:
            # Only counters and fixed finding codes are persisted. CLI output may contain workspace data.
            report.write(json.dumps(result, sort_keys=True) + "\n")
            report.flush()
            os.fsync(report.fileno())


def check_candidate_fields(release, release_id, version, manifest):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._/:-]*", release):
        raise ValueError("Invalid candidate image reference")
    if not re.fullmatch(r"sha256:[0-9a-f]{64}", release_id):
        raise ValueError("Expected a full sha256 candidate image ID")
    check_version(version)
    if not re.fullmatch(r"[0-9a-f]{64}", manifest):
        raise ValueError("Invalid candidate migration manifest digest")


def check_version(version):
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._+-]*", version):
        raise ValueError("Invalid candidate version")


def image_metadata(docker, release):
    identifier, _, labels = output(*docker, "image", "inspect", "--format",
                                    "{{.Id}} {{json .Config.Labels}}", release).partition(" ")
    return identifier, json.loads(labels) or {}


def check_image_metadata(metadata, release_id, version, manifest):
    identifier, labels = metadata
    if identifier != release_id:
        raise ValueError("Candidate image ID does not match")
    if labels.get(VERSION_LABEL) != version:
        raise ValueError("Candidate image version does not match")
    if labels.get(MIGRATIONS_LABEL) != manifest:
        raise ValueError("Candidate image migration manifest does not match the checkout")


def legacy_recovery(release_id):
    command = shlex.join([*COMPOSE, *START[:-1], "--force-recreate", "app"])
    print(f"Same-version legacy recovery: stop app, set BIFROST_IMAGE={release_id} and "
          "BIFROST_SNAPSHOT_READ_MODE=legacy in .env, "
          f"then run BIFROST_IMAGE={release_id} BIFROST_SNAPSHOT_READ_MODE=legacy {command}", file=sys.stderr)


def deploy(directory, release, release_id, version, manifest, expected):
    check_candidate_fields(release, release_id, version, manifest)
    os.chdir(directory)
    os.umask(0o077)
    os.environ.pop("BIFROST_IMAGE", None)
    os.environ.pop("BIFROST_SNAPSHOT_READ_MODE", None)
    if not shutil.which("curl"):
        raise ValueError("The deployment host needs curl to check public HTTPS")
    with Path(".deploy.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        config = json.loads(output(*COMPOSE, "config", "--format", "json"))
        app = config["services"]["app"]
        if app["environment"].get("BIFROST_EXPECT_DATABASE") != "bifrost":
            raise ValueError("Compose is not configured for the bifrost production database")
        mode_key = "BIFROST_SNAPSHOT_READ_MODE"
        mode = app["environment"].get(mode_key)
        if mode not in ("independent", "legacy"):
            raise ValueError("Update the app environment in the installed Compose to map BIFROST_SNAPSHOT_READ_MODE before deploying")
        other_mode = "legacy" if mode == "independent" else "independent"
        probe_env = dict(os.environ, **{mode_key: other_mode})
        probe = json.loads(output(*COMPOSE, "config", "--format", "json", env=probe_env))
        if probe["services"]["app"]["environment"].get(mode_key) != other_mode:
            raise ValueError("Installed Compose must pass through BIFROST_SNAPSHOT_READ_MODE")
        check_image_metadata(image_metadata(DOCKER, release), release_id, version, manifest)
        # Pin the Compose operations to the same immutable image even if the release tag moves.
        release_env = dict(os.environ, BIFROST_IMAGE=release_id)
        candidate = json.loads(output(*COMPOSE, "config", "--format", "json", env=release_env))["services"]["app"]
        environment = candidate["environment"]
        if candidate["image"] != release_id or environment.get(mode_key) != mode:
            raise ValueError("Installed Compose must use the candidate image and read mode")
        # Older Compose supports --pull on up but follows the service policy on run.
        if candidate.get("pull_policy") not in (None, "missing", "if_not_present", "never"):
            raise ValueError("Compose app pull_policy must allow reusing the local candidate image")
        if (environment.get("BIFROST_EXPECT_DATABASE") != "bifrost"
                or environment.get("DATABASE_URL_FILE") != DATABASE_URL_FILE
                or environment.get("BIFROST_HISTORY_DATABASE_URL")
                or database_mount(candidate) != database_mount(app)):
            raise ValueError("Candidate must use the existing production database URL file and target guard")
        containers = output(*DOCKER, "container", "ls", "--all", "--quiet",
                            "--filter", f"label=com.docker.compose.project={config['name']}",
                            "--filter", "label=com.docker.compose.service=app",
                            "--filter", "label=com.docker.compose.oneoff=False").splitlines()
        if len(containers) != 1:
            raise ValueError("Expected exactly one existing production app container")
        container = containers[0]
        previous = app["image"]
        previous_id = image_id(previous)
        active_id, state = output(*DOCKER, "inspect", "--format", "{{.Image}} {{.State.Status}}", container).split()
        if state not in ("running", "exited") or (active_id != previous_id and state != "exited"):
            raise ValueError("The existing container does not match its configured production image")
        old_env = Path(".env").read_bytes()
        if mode == "legacy" and not re.search(
            rb"(?m)^[ \t]*(?:export[ \t]+)?BIFROST_SNAPSHOT_READ_MODE[ \t]*=[ \t]*"
            rb"(?:legacy|'legacy'|\"legacy\")(?:[ \t]+#[^\r\n]*)?[ \t]*\r?$", old_env
        ):
            raise ValueError("Set BIFROST_SNAPSHOT_READ_MODE=legacy explicitly in the deployment .env")
        new_env, count = re.subn(rb"(?m)^BIFROST_IMAGE=[^\r\n]*(?=\r?$)", b"BIFROST_IMAGE=" + release.encode(), old_env)
        if count != 1:
            raise ValueError("Expected one BIFROST_IMAGE assignment in the production .env")
        client, verify_archive = database_client(app, container)
        applied = migration_ledger(client)
        if applied != expected[:len(applied)]:
            raise ValueError("Production migrations are not a prefix of the release migrations")
        pending = expected[len(applied):]
        print(f"Previous production image: {previous}", flush=True)
        attempt = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + secrets.token_hex(6)
        report_path = history_report_path(attempt) if mode == "independent" else None
        migration_started = False
        history_started = False
        configured = False
        try:
            run(*COMPOSE, *STOP)
            backup_database(client, verify_archive, attempt)
            if pending:
                print("Applying pending migrations: " + ", ".join(pending), flush=True)
                migration_started = True
                run(*COMPOSE, *COMPOSE_RUN, "app", "-mode", "readonly",
                    "-migrate", env=release_env)
                if migration_ledger(client) != expected:
                    raise ValueError("The migration ledger does not match the new release")
            if report_path is not None:
                with open_history_report(report_path) as report:
                    # A failing or interrupted migrator may already have committed some history.
                    history_started = True
                    run_history_gate(report, release_env)
            if image_id(release) != release_id:
                raise ValueError("Candidate image tag changed during deployment")
            save_env(new_env)
            configured = True
            run(*COMPOSE, *START[:-1], "--force-recreate", "app", env=release_env)
            new_container = output(*COMPOSE, "ps", "--all", "--quiet", "app")

            def starting():
                live = output(*DOCKER, "inspect", "--format",
                              "{{.Image}} {{.State.Status}} {{.RestartCount}}", new_container)
                return live == f"{release_id} running 0"

            origin, assets = verify_origin(candidate, starting)
            if not starting():
                raise ValueError("The requested release is not running cleanly")
        except (OSError, ValueError, http.client.HTTPException, subprocess.SubprocessError, KeyboardInterrupt) as error:
            if isinstance(error, OriginStartupTimeout):
                print("The release container is still running. Check its startup logs and origin readiness.", file=sys.stderr)
                legacy_recovery(release_id)
                raise
            if history_started:
                legacy_recovery(release_id)
            try:
                if not history_started and state == "running" and (not migration_started or migration_ledger(client) == applied):
                    if configured:
                        save_env(old_env)
                        run(*COMPOSE, *START, env=dict(os.environ, BIFROST_IMAGE=previous_id))
                    else:
                        # The stopped container retains its original read mode even when .env was edited for this cutover.
                        run(*DOCKER, "start", container)
                    verify_origin(app)
                    print(f"Restored previous application image {previous}", flush=True)
                else:
                    if configured:
                        run(*COMPOSE, *STOP)
                    if not history_started:
                        print(f"Verify database compatibility before starting {previous}.", file=sys.stderr)
            except (OSError, ValueError, http.client.HTTPException, subprocess.SubprocessError) as recovery_error:
                print(f"Could not confirm application recovery: {recovery_error}", file=sys.stderr)
            raise
        print(f"Production is running {release} ({release_id})", flush=True)
        verify_public(origin, assets)


def migration_manifest(root):
    paths = sorted((root / "db/migrations").glob("*.sql"))
    if not paths:
        raise ValueError("The release has no migration files")
    manifest = hashlib.sha256()
    for path in paths:
        manifest.update(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}\n".encode())
    return [path.name for path in paths], manifest.hexdigest()


def build_and_deploy(candidate_image=None, candidate_image_id=None, version=None):
    reuse = candidate_image is not None or candidate_image_id is not None
    if reuse and not (candidate_image and candidate_image_id and version):
        raise ValueError("Candidate reuse requires --candidate-image, --candidate-image-id and --version")
    migrations, manifest = migration_manifest(ROOT)
    context = os.environ.get("BIFROST_DEPLOY_CONTEXT", "pve-docker")
    directory = os.environ.get("BIFROST_DEPLOY_DIR", "/opt/stacks/bifrost")
    docker = ("docker", "--context", context)
    if reuse:
        release, release_id = candidate_image, candidate_image_id
        check_candidate_fields(release, release_id, version, manifest)
    else:
        stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
        tag = f"prod-{stamp}-{secrets.token_hex(3)}"
        release = f"bifrost:{tag}"
        if version is None:
            version = tag
        check_version(version)
    endpoint = urlsplit(output("docker", "context", "inspect", "--format", '{{(index .Endpoints "docker").Host}}', context))
    if endpoint.scheme != "ssh" or not endpoint.hostname or endpoint.password or endpoint.path not in ("", "/"):
        raise ValueError("Production deployment requires an SSH Docker context")
    ssh = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"]
    if endpoint.port:
        ssh += ["-p", str(endpoint.port)]
    host = f"{endpoint.username}@{endpoint.hostname}" if endpoint.username else endpoint.hostname
    if not reuse:
        run(*docker, "build", "--label", f"{VERSION_LABEL}={version}", "--label", f"{MIGRATIONS_LABEL}={manifest}",
            "--tag", release, str(ROOT))
    metadata = image_metadata(docker, release)
    if not reuse:
        release_id = metadata[0]
        check_candidate_fields(release, release_id, version, manifest)
    check_image_metadata(metadata, release_id, version, manifest)
    script = Path(__file__).read_bytes()
    command = shlex.join(["python3", "-u", "-", "remote", directory, release, release_id, version, manifest, *migrations])
    run(*ssh, "--", host, command, input=script)


if __name__ == "__main__":
    try:
        if sys.argv[1:2] == ["remote"]:
            deploy(*sys.argv[2:7], sys.argv[7:])
        else:
            parser = argparse.ArgumentParser(description=__doc__)
            parser.add_argument("--candidate-image", help="existing image tag in the deployment Docker context")
            parser.add_argument("--candidate-image-id", help="full sha256 image ID of the existing candidate")
            parser.add_argument("--version", help="expected org.opencontainers.image.version label")
            build_and_deploy(**vars(parser.parse_args()))
    except (OSError, ValueError, http.client.HTTPException, subprocess.SubprocessError) as error:
        sys.exit(str(error))
