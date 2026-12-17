"""Exercise a candidate image against disposable, offline PostgreSQL only."""
import argparse
import base64
import hashlib
import json
from contextlib import ExitStack
from pathlib import Path
import secrets
import subprocess
import time


MIGRATIONS = Path(__file__).resolve().parents[1] / "db/migrations"
DATABASE = "snapshot_rehearsal"
PG_IMAGE = "postgres:16-alpine"


def legacy_schema(token):
    statements = ["BEGIN;"]
    for file in sorted(MIGRATIONS.glob("*.sql")):
        if int(file.name[:3]) > 31:
            break
        statements.append(file.read_text())
        if file.name.startswith("001_"):
            statements.append("""CREATE TABLE bifrost.schema_migrations(
                name text primary key, applied_at timestamptz not null default now());""")
        statements.append(f"INSERT INTO bifrost.schema_migrations(name) VALUES ('{file.name}');")
    statements += [f"""
    SET search_path TO bifrost;
    INSERT INTO workspace_config VALUES(true,'readonly');
    INSERT INTO auth_admin VALUES(true,decode(repeat('00',32),'hex'),'fixture','');
    INSERT INTO auth_sessions(token_hash,user_id,expires_at)
      SELECT decode('{hashlib.sha256(token).hexdigest()}','hex'),user_id,now()+interval '1 hour' FROM auth_admin;
    INSERT INTO accounts(id,provider,external_account_id,alias,enabled_from)
      VALUES(gen_random_uuid(),'binance','fixture','fixture','2025-01-01');
    INSERT INTO current_batches(id,requested_at,accounts,expected_scopes)
      SELECT gen_random_uuid(),at_time,jsonb_build_array(id),
             jsonb_build_object(id::text,jsonb_build_object('provider','binance','scopes',jsonb_build_array('spot')))
      FROM accounts CROSS JOIN generate_series('2025-02-02 15:30Z'::timestamptz,
         '2025-02-03 15:30Z'::timestamptz,interval '1 day') at_time;
    INSERT INTO current_runs(batch_id,account_id,wallet,state,observed_at,payload,quantity_complete)
      SELECT b.id,a.id,'spot','succeeded',requested_at+interval '1 second',
        jsonb_build_object('ObservedAt',requested_at+interval '1 second','Complete',true),true
      FROM current_batches b CROSS JOIN accounts a;
    INSERT INTO current_items(batch_id,account_id,wallet,item_key,asset,asset_class,quantity,price_usd,usd_value,quote_info)
      SELECT b.id,a.id,'spot','BTC','BTC','other',2,90000,180000,
        jsonb_build_object('source','synthetic','path','BTC/USD','pricedAt',requested_at)
      FROM current_batches b CROSS JOIN accounts a;
    INSERT INTO historical_estimates SELECT '2025-02-02 15:45Z',b.id,c.id,a.id,'spot','BTC','BTC',
      2,91000,182000,'fixture','fixture' FROM accounts a,current_batches b,current_batches c
      WHERE b.requested_at<c.requested_at;
    COMMIT;
    """]
    return "\n".join(statements)


def check(condition, message):
    if not condition:
        raise RuntimeError(message)


def rehearse(context, image):
    name = "bifrost-check-" + secrets.token_hex(6)
    token = secrets.token_bytes(32)
    cookie = base64.urlsafe_b64encode(token).decode().rstrip("=")
    docker = ["docker", "--context", context]

    def call(*args, data=None, code=0):
        result = subprocess.run([*docker, *args], input=data, text=True, stdout=subprocess.PIPE,
                                timeout=180)
        check(result.returncode == code, f"{args[0]} returned {result.returncode}, expected {code}")
        return result.stdout.strip()

    with ExitStack() as cleanup:
        network = call("network", "create", "--internal", name)
        cleanup.callback(call, "network", "rm", network)
        volume = call("volume", "create")
        cleanup.callback(call, "volume", "rm", volume)
        db = call("run", "-d", "--pull=never", "--network", name, "--network-alias", "pg",
                  "--tmpfs", "/var/lib/postgresql/data:rw,size=256m", "-v", volume + ":/fixture",
                  "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-e", "POSTGRES_DB=" + DATABASE, PG_IMAGE)
        cleanup.callback(call, "rm", "-fv", db)
        call("exec", db, "sh", "-ec", """
            for i in $(seq 1 60); do pg_isready -h 127.0.0.1 -U postgres && break; sleep 1; done
            echo postgres://postgres@pg/snapshot_rehearsal?sslmode=disable >/fixture/url
            head -c32 /dev/urandom | base64 >/fixture/key
            chown 10001:10001 /fixture/url /fixture/key
            chmod 400 /fixture/url /fixture/key
        """)

        def sql(statement, database=DATABASE):
            return call("exec", "-i", db, "psql", "-XqAt", "-v", "ON_ERROR_STOP=1",
                        "-U", "postgres", "-d", database, data=statement)

        sql(legacy_schema(token), "postgres")
        call("exec", db, "sh", "-ec", f"""
            pg_dump -U postgres -Fc postgres >/tmp/fixture.dump
            pg_restore --exit-on-error -U postgres -d {DATABASE} /tmp/fixture.dump
        """)
        size = f"SELECT pg_database_size('{DATABASE}');"
        before = int(sql(size))
        opts = ["--network", name, "--pull=never", "--read-only", "--cap-drop=ALL",
                "-v", volume + ":/fixture:ro", "-e", "DATABASE_URL_FILE=/fixture/url",
                "-e", "BIFROST_EXPECT_DATABASE=" + DATABASE]
        start = time.monotonic()
        call("run", "--rm", *opts, image, "-mode", "readonly", "-migrate")
        applied = sql("SELECT name FROM bifrost.schema_migrations ORDER BY name;")
        check(applied.splitlines() == sorted(f.name for f in MIGRATIONS.glob("*.sql")), "migration ledger mismatch")

        def history(*args, code=0):
            out = call("run", "--rm", *opts, "--entrypoint", "/app/bifrost-history",
                       image, *args, "-all", "-summary-only", code=code)
            return json.loads(out)

        def app_env(mode):
            return ["-e", "MASTER_KEY_FILE=/fixture/key", "-e", "BIFROST_DISABLE_AUTO_SYNC=1",
                    "-e", "BIFROST_LISTEN_ADDR=0.0.0.0:8080", "-e", "BIFROST_PUBLIC_ORIGIN=https://fixture.test",
                    "-e", "BIFROST_SNAPSHOT_READ_MODE=" + mode]

        def expect_blocked(reason):
            app = call("run", "-d", *opts, *app_env("independent"), image)
            try:
                for _ in range(40):
                    if call("inspect", "-f", "{{.State.Status}}", app) == "exited":
                        break
                    time.sleep(0.25)
                check(call("inspect", "-f", "{{.State.ExitCode}}", app) == "1", "unexpected application exit")
                logs = subprocess.check_output([*docker, "logs", app], stderr=subprocess.STDOUT, text=True, timeout=15)
                check("independent snapshot reads blocked: " + reason in logs, "wrong startup rejection")
            finally:
                call("rm", "-fv", app)

        check(history("verify", code=3)["pending"] == 2, "missing pending batches")
        expect_blocked("pending=2 differences=0")
        check(history("migrate", "-limit", "1")["convertedBatches"] == 1, "first batch")
        check(history("migrate")["convertedBatches"] == 1, "resume failed")
        check(history("migrate")["convertedBatches"] == 0, "not idempotent")
        summary = history("verify")
        check(summary["batches"] == summary["confirmations"] == 2 and
              summary["manualEstimates"] == 1 and summary["pending"] == summary["differences"] == 0,
              "unexpected reconciliation")
        check(sql("""SET search_path TO bifrost;
          SELECT count(*),sum(quantity) FROM quantity_versions;
          SELECT count(*),sum(reference_price) FROM price_observations;
          SELECT count(*),sum(usd_value) FROM current_items;
          SELECT sum(estimated_usd) FROM historical_estimates;""").splitlines() ==
              ["1|2", "2|180000", "2|360000", "182000"], "unexpected balances")
        print("Synthetic upgrade and reconciliation", summary,
              "elapsedSeconds", round(time.monotonic()-start, 2), "databaseDeltaBytes", int(sql(size))-before)
        account = sql("SELECT id FROM bifrost.accounts;")
        for mode in ("independent", "legacy", "independent"):
            started = time.monotonic()
            app = call("run", "-d", *opts, "--network-alias", "candidate",
                       *app_env(mode), image)
            try:
                response = call("exec", db, "sh", "-ec", f"""
                    for i in $(seq 1 20); do
                      wget -qO- --header='Host: fixture.test' --header='Cookie: __Host-bifrost_session={cookie}' \
                          http://candidate:8080/api/v1/capabilities && exit 0
                      sleep 1
                    done
                    exit 1
                """)
                check(json.loads(response)["independentSnapshots"] == (mode == "independent"), "wrong read mode")
                print(mode, "readySeconds", round(time.monotonic()-started, 2))
                for day, expected in (("02", "182000"), ("03", "180000")):
                    body = call("exec", db, "wget", "-qO-", "--header=Host: fixture.test",
                                f"--header=Cookie: __Host-bifrost_session={cookie}",
                                f"http://candidate:8080/api/v1/calendar/2025-02-{day}?accountIds={account}")
                    check(json.loads(body)["closingUsd"] == expected, f"calendar mismatch for {day}")
                if mode == "legacy":
                    call("exec", db, "sh", "-ec", f"""
                        wget -SO /dev/null --header='Host: fixture.test' --header='Cookie: __Host-bifrost_session={cookie}' \
                          'http://candidate:8080/api/v1/valuation?basis=latest' 2>&1 | grep -q 'HTTP/1.1 404'
                    """)
            finally:
                call("rm", "-fv", app)
        sql("UPDATE bifrost.current_items SET usd_value=1;")
        check(history("verify", code=3)["differences"] > 0, "mismatch not rejected")
        expect_blocked("pending=0 differences=")
        print("Mismatch correctly blocked")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--context", required=True)
    parser.add_argument("image")
    args = parser.parse_args()
    rehearse(args.context, args.image)
