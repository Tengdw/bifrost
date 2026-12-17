"""Build and rehearse a committed Bifrost candidate without touching the live stack."""
import json
import os
import secrets
import subprocess
import sys
import tempfile

import deploy_prod as release
from rehearse_snapshots import rehearse


def prepare():
    root = release.ROOT
    git = ("git", "-C", str(root))
    if release.output(*git, "status", "--porcelain", "--untracked-files=normal"):
        raise ValueError("Commit the preparation changes before building a candidate")
    revision = release.output(*git, "rev-parse", "HEAD")
    context = os.environ.get("BIFROST_DEPLOY_CONTEXT", "pve-docker")
    docker = ("docker", "--context", context)
    tag = f"bifrost:candidate-{revision[:12]}-{secrets.token_hex(3)}"
    _, manifest = release.migration_manifest(root)
    # Only the tracked build inputs enter the remote builder, never the host runtime directory.
    # SSH BuildKit may request the context twice when resolving a Dockerfile frontend.
    with tempfile.TemporaryDirectory(prefix="bifrost-build-") as directory:
        archive = subprocess.check_output((*git, "archive", revision, "--", ".dockerignore", "Dockerfile",
                                          "go.mod", "go.sum", "cmd", "internal", "db", "web"))
        subprocess.run(["tar", "-xf", "-", "-C", directory], input=archive, check=True)
        release.run(*docker, "build", "--label", f"{release.VERSION_LABEL}={revision}",
                    "--label", f"{release.MIGRATIONS_LABEL}={manifest}", "--tag", tag, directory)
    metadata = release.image_metadata(docker, tag)
    image_id = metadata[0]
    release.check_candidate_fields(tag, image_id, revision, manifest)
    release.check_image_metadata(metadata, image_id, revision, manifest)
    rehearse(context, image_id)
    release.check_image_metadata(release.image_metadata(docker, tag), image_id, revision, manifest)
    print(json.dumps(dict(context=context, image=tag, imageId=image_id, version=revision,
                          migrationsSHA256=manifest, rehearsal="passed")))


if __name__ == "__main__":
    try:
        prepare()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
