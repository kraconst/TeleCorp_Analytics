"""Run from the repository root with frontend/dist and Chromium installed."""

import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile


OVERRIDE = """
services:
  postgres:
    ports: !reset []
  app:
    env_file: !reset []
    environment:
      AUTH_REQUIRED: "true"
      JWT_SECRET: ${JWT_SECRET:?}
  slovnet:
    volumes:
      - ./services/slovnet/test_server.py:/app/test_server.py:ro
  caddy:
    ports: !override ["127.0.0.1::80"]
    networks: [default, edge]
networks:
  default:
    internal: true
  edge: {}
"""

RECOGNIZE = """
import json
from urllib.request import Request, urlopen

data = json.dumps({"texts": ["Иван Иванов приехал в Москву."]}).encode()
request = Request("http://127.0.0.1:8091/recognize", data, {"Content-Type": "application/json"})
with urlopen(request, timeout=20) as response:
    entities, = json.load(response)["entities"]
if not {"PERSON", "LOCATION"} <= {entity["kind"] for entity in entities}:
    raise SystemExit("Missing PERSON or LOCATION in Slovnet response")
"""


def run_stack(directory):
    empty = directory / "empty.env"
    empty.touch()
    override = directory / "ci.yml"
    override.write_text(OVERRIDE, encoding="utf-8")
    project = "telecorp-ci-" + secrets.token_hex(8)
    allowed = (
        "PATH", "HOME", "PLAYWRIGHT_BROWSERS_PATH", "USERPROFILE", "APPDATA",
        "LOCALAPPDATA", "SYSTEMROOT", "PROGRAMDATA", "PROGRAMFILES", "TEMP",
        "TMP", "COMSPEC", "PATHEXT", "WINDIR",
    )
    env = {key: os.environ[key] for key in allowed if key in os.environ}
    compose_env = dict(env, DB_PASSWORD=secrets.token_hex(32), JWT_SECRET=secrets.token_hex(32))

    def compose(*args, **kwargs):
        return subprocess.run(
            ["docker", "compose", "--env-file", empty, "-p", project,
             "-f", "docker-compose.yml", "-f", override, *args],
            check=True, text=True, encoding="utf-8", env=compose_env, **kwargs,
        )

    try:
        compose("build", "app", "slovnet")
        compose("up", "-d", "--wait", "--wait-timeout", "180", "postgres", "app", "slovnet", "caddy")
        compose("exec", "-T", "slovnet", "python", "-B", "-m", "unittest", "test_server")
        compose("exec", "-T", "slovnet", "python", "-B", "-", input=RECOGNIZE)

        password = secrets.token_hex(20)
        compose("exec", "-T", "postgres", "psql", "-X", "-v", "ON_ERROR_STOP=1",
                "-U", "telecorp", "-d", "telecorp_db", input=f"""
            CREATE EXTENSION IF NOT EXISTS pgcrypto;
            UPDATE employees SET name = 'CI Employee' WHERE id = 1 AND company_id = 1;
            INSERT INTO users (company_id, email, password_hash, role, employee_id)
            VALUES (1, 'owner@example.invalid', crypt('{password}', gen_salt('bf')), 'owner', 1);
        """)
        address = compose("port", "caddy", "80", stdout=subprocess.PIPE).stdout.strip()
        match = re.fullmatch(r"127\.0\.0\.1:([1-9][0-9]{0,4})", address)
        if not match or int(match[1]) > 65535:
            raise RuntimeError("Expected a loopback port for Caddy")
        subprocess.run(["node", ".github/ci/browser.cjs", "http://" + address],
                       check=True, env=dict(env, CI_LOGIN_PASSWORD=password))
    finally:
        compose("down", "--volumes", "--rmi", "local", "--timeout", "10")


if __name__ == "__main__":
    if os.path.lexists(".env"):
        raise SystemExit("Run in a clean checkout without .env")
    with tempfile.TemporaryDirectory() as directory:
        run_stack(Path(directory))
