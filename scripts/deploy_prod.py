"""Build the current checkout and update an existing SSH Docker deployment."""

import argparse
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
    if os.access(bin_dir / "psql", os.X_OK):
        environment = dict(PATH=os.defpath, PGSSLMODE="require", PGCONNECT_TIMEOUT="8",
                           LD_LIBRARY_PATH=str(private_tools / "usr/lib/x86_64-linux-gnu"))

        def client(program, *args, stdout=subprocess.PIPE, timeout=20):
            with tempfile.NamedTemporaryFile(mode="w", dir=private_tools, prefix=".pgpass-") as f:
                f.write(password_line)
                f.flush()
                return run(bin_dir / program, *connection, *args, env=dict(environment, PGPASSFILE=f.name),
                           stdout=stdout, timeout=timeout).stdout

        return client

    networks = json.loads(output(*DOCKER, "inspect", "--format", "{{json .NetworkSettings.Networks}}", container))
    if len(networks) != 1:
        raise ValueError("Expected one application network for the PostgreSQL client")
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

    return client


def migration_ledger(client):
    sql = ("BEGIN READ ONLY; SELECT current_database(); "
           "SELECT mode FROM bifrost.workspace_config WHERE singleton; "
           "SELECT name FROM bifrost.schema_migrations ORDER BY name COLLATE \"C\"; COMMIT")
    rows = client("psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-c", sql).decode().splitlines()
    if rows[:2] != ["bifrost", "readonly"]:
        raise ValueError("The database is not the production readonly Bifrost workspace")
    return rows[2:]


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
        applied = migration_ledger(database_client(app, container))
        if applied != expected:
            if applied == expected[:len(applied)]:
                raise ValueError("Pending database migrations: " + ", ".join(expected[len(applied):])
                                 + ". Deployment cancelled before replacement. Plan database changes separately.")
            raise ValueError("Production migration ledger differs from the release. Deployment cancelled before replacement.")
        if image_id(release) != release_id:
            raise ValueError("Candidate image tag changed during deployment")
        print(f"Previous production image: {previous}", flush=True)
        print("Production migration ledger matches the release", flush=True)
        save_env(new_env)
        try:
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
                raise
            try:
                save_env(old_env)
                if state == "running":
                    run(*COMPOSE, *START, env=dict(os.environ, BIFROST_IMAGE=previous_id))
                    verify_origin(app)
                    print(f"Restored previous application image {previous}", flush=True)
                else:
                    run(*COMPOSE, *STOP)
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
