"""Rehearse Wave 3 upgrades from the repository root after building telecorp-ci:local."""

import os
import secrets
import subprocess
import time
from contextlib import contextmanager
from pathlib import Path


UP = sorted(Path("migrations").glob("*.up.sql"))
FIXTURE = """
INSERT INTO accounts(company_id, employee_id, phone) VALUES (1, 1, '+10000000000');
INSERT INTO contacts(company_id, telegram_user_id, name)
SELECT 1, g, 'fixture'||g FROM generate_series(1,3) g;
INSERT INTO chats(account_id, contact_id) SELECT 1, id FROM contacts;
INSERT INTO messages(chat_id, telegram_message_id, direction, text, sent_at)
SELECT id, g, CASE WHEN g%2=1 THEN 'in' ELSE 'out' END, 'test '||g,
       now()-g*interval '1 min' FROM chats CROSS JOIN generate_series(1,10) g;
"""
MESSAGES = "SELECT id, chat_id, telegram_message_id, direction, text, sent_at FROM messages ORDER BY id"
OBJECTS = """
SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace
AND relname IN ('metric_widgets', 'metric_notification_reads', 'metric_notifications',
                'summary_jobs', 'summary_job_lease_seq', 'uq_users_company_id_id');
"""


def docker(*args, data=None, env=None):
    return subprocess.run(["docker", *args], input=data, stdout=subprocess.PIPE,
                          check=True, env=env, timeout=180).stdout.decode().strip()


@contextmanager
def container(network, password_key, password, *args):
    cid = docker("create", "--network", network, "-e", password_key, *args,
                 env={**os.environ, password_key: password})
    try:
        docker("start", cid)
        yield cid
    finally:
        docker("rm", "-fv", cid)


def wait_for(cid, *probe):
    for _ in range(60):
        if subprocess.run(["docker", "exec", cid, *probe], stdout=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL, timeout=5).returncode == 0:
            return
        if docker("inspect", "-f", "{{.State.Running}}", cid) != "true":
            break
        time.sleep(1)
    raise RuntimeError(f"{probe[0]} readiness check failed")


def sql(pg, db, query):
    return docker("exec", "-i", pg, "psql", "-XqAt", "-v", "ON_ERROR_STOP=1",
                  "-U", "postgres", "-d", db, data=query.encode())


def verify(pg, db, version, messages):
    ledger = sql(pg, db, "SELECT version FROM schema_migrations ORDER BY version")
    if ledger.splitlines() != [p.name for p in UP[:version]]:
        raise RuntimeError(f"{db}: unexpected migration ledger at {version}: {ledger}")
    if sql(pg, db, MESSAGES) != messages:
        raise RuntimeError(f"{db}: messages changed at {version}")
    if sql(pg, db, OBJECTS) != ("6" if version == 27 else "0"):
        raise RuntimeError(f"{db}: unexpected Wave 3 objects at {version}")


def restore_copy(pg, db, version, messages):
    copy = f"{db}_copy_{version}"
    docker("exec", pg, "pg_dump", "-U", "postgres", "-Fc", "-f", "/tmp/ci.dump", db)
    docker("exec", pg, "createdb", "-U", "postgres", "-T", "template0", copy)
    docker("exec", pg, "pg_restore", "-U", "postgres", "--exit-on-error",
           "--single-transaction", "-d", copy, "/tmp/ci.dump")
    verify(pg, copy, version, messages)


def rehearse(network, pg, password, start):
    db = f"upgrade_{start}"
    print(f"Testing {start} -> 27 -> 24", flush=True)
    docker("exec", pg, "createdb", "-U", "postgres", db)
    sql(pg, db, """CREATE TABLE schema_migrations (
        version VARCHAR(255) PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now());""")
    for path in UP[:start]:
        sql(pg, db, f"""BEGIN;
            {path.read_text(encoding='utf-8')}
            INSERT INTO schema_migrations(version) VALUES ('{path.name}');
            COMMIT;""")
    sql(pg, db, FIXTURE)
    messages = sql(pg, db, MESSAGES)
    if len(messages.splitlines()) != 30:
        raise RuntimeError(f"{db}: incomplete fixture")
    verify(pg, db, start, messages)
    restore_copy(pg, db, start, messages)

    with container(network, "DB_PASSWORD", password, "-e", "DB_HOST=pg",
                   "-e", "DB_USER=postgres", "-e", f"DB_NAME={db}", "telecorp-ci:local") as api:
        wait_for(api, "wget", "-T", "2", "-qO-", "http://127.0.0.1:8080/health")
        verify(pg, db, 27, messages)
    restore_copy(pg, db, 27, messages)
    for path in reversed(UP[24:]):
        down = path.with_name(path.name.replace(".up.sql", ".down.sql"))
        sql(pg, db, f"""BEGIN;
            {down.read_text(encoding='utf-8')}
            DELETE FROM schema_migrations WHERE version = '{path.name}';
            COMMIT;""")
    verify(pg, db, 24, messages)
    print(f"{db}: health, ledger, data, restore and rollback passed", flush=True)


def main():
    if [p.name[:6] for p in UP] != [f"{i:06d}" for i in range(1, 28)]:
        raise RuntimeError("Expected Wave 3 migration sequence 1..27")
    network = "telecorp-ci-" + secrets.token_hex(8)
    password = secrets.token_hex(24)
    docker("network", "create", "--internal", network)
    try:
        with container(network, "POSTGRES_PASSWORD", password,
                       "--network-alias", "pg", "postgres:16-alpine") as pg:
            wait_for(pg, "pg_isready", "-h", "127.0.0.1", "-U", "postgres")
            for start in (13, 24):
                rehearse(network, pg, password, start)
    finally:
        docker("network", "rm", network)


if __name__ == "__main__":
    main()
