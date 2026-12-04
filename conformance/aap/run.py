#!/usr/bin/env python3
"""AAP conformance suite (RFC Agent-Application Protocol, section 20.2).

Replays the JSON cases in cases/ against a live Application and runs a small
reference Agent (SSE, Last-Event-ID, dedupe, ack, backoff) for the rows that
name the Agent rather than the Application.

Standard library only. Examples:

    python3 run.py --base http://127.0.0.1:8820 --fixtures aap-fixtures.json
    python3 run.py --base http://127.0.0.1:8820 --agent-key agt_... \
        --tool-restart "Ops Demo__restart_service" --tool-metric "Ops Demo__get_service_metrics"
    python3 run.py --self-test        # Agent-side rows only, no server needed

Exit code 0 when every runnable case passed (skips do not fail the run).
"""

import argparse
import http.client
import http.cookiejar
import json
import os
import random
import re
import socket
import ssl
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
CASES = os.path.join(HERE, "cases")

PROBLEM_CT = "application/problem+json"
ALLOWED_RISK = ("read", "write", "destructive")


# ---------------------------------------------------------------------------
# HTTP basics
# ---------------------------------------------------------------------------

class Resp:
    def __init__(self, status, headers, body):
        self.status = status
        self.headers = {k.lower(): v for k, v in headers}
        self.body = body

    @property
    def text(self):
        return self.body.decode("utf-8", "replace")

    @property
    def json(self):
        try:
            return json.loads(self.body.decode("utf-8"))
        except Exception:
            return None

    def header(self, name):
        return self.headers.get(name.lower(), "")

    def __str__(self):
        return "%d %s" % (self.status, self.text[:300])


def http_request(base, method, path, headers=None, body=None, timeout=10, stream=False):
    """One request with http.client. stream=True returns the open connection."""
    url = urllib.parse.urlsplit(base.rstrip("/") + path)
    cls = http.client.HTTPSConnection if url.scheme == "https" else http.client.HTTPConnection
    conn = cls(url.hostname, url.port, timeout=timeout)
    target = url.path or "/"
    if url.query:
        target += "?" + url.query
    data = None
    if body is not None:
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
    h = {"Accept": "application/json"}
    if data is not None:
        h["Content-Type"] = "application/json"
    h.update(headers or {})
    conn.request(method, target, body=data, headers=h)
    r = conn.getresponse()
    if stream:
        return conn, r
    raw = r.read()
    conn.close()
    return Resp(r.status, r.getheaders(), raw)


class PortalSession:
    """A human session: Dex form login, cookie jar, plain JSON requests."""

    def __init__(self, base, email, password="password"):
        self.base = base.rstrip("/")
        self.email = email
        self.jar = http.cookiejar.CookieJar()
        self.op = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        self._login(password)

    def _login(self, password):
        r = self.op.open(self.base + "/api/auth/login")
        for _ in range(6):
            html = r.read().decode("utf-8", "replace")
            url = r.geturl()
            if url.startswith(self.base) and "/dex/" not in url and 'name="password"' not in html:
                break
            m = re.search(r'<form[^>]*action="([^"]+)"', html)
            action = urllib.parse.urljoin(url, m.group(1).replace("&amp;", "&")) if m else url
            if 'name="password"' in html:
                data = {"login": self.email, "password": password}
            else:
                data = dict(re.findall(r'name="([^"]+)"\s+value="([^"]*)"', html))
                data["approval"] = "approve"
            r = self.op.open(action, urllib.parse.urlencode(data).encode())
        me = self.request("GET", "/api/auth/session").json or {}
        if not (me.get("user") or me.get("email") or me.get("id")):
            raise RuntimeError("portal login failed for %s: %s" % (self.email, me))

    def request(self, method, path, body=None, headers=None, timeout=20):
        data = json.dumps(body).encode() if body is not None else None
        h = {"Content-Type": "application/json"}
        h.update(headers or {})
        rq = urllib.request.Request(self.base + path, data=data, method=method, headers=h)
        try:
            with self.op.open(rq, timeout=timeout) as r:
                return Resp(r.status, r.getheaders(), r.read())
        except urllib.error.HTTPError as e:
            return Resp(e.code, list(e.headers.items()), e.read())


# ---------------------------------------------------------------------------
# SSE and the reference Agent
# ---------------------------------------------------------------------------

class SSEConn:
    """One SSE response. read() returns ("event", ev) | ("timeout", None) | ("eof", None)."""

    def __init__(self, base, path, headers, timeout):
        self.conn, self.resp = http_request(base, "GET", path, headers=headers,
                                            timeout=timeout, stream=True)
        self.status = self.resp.status
        self.headers = {k.lower(): v for k, v in self.resp.getheaders()}
        self.sock = self.conn.sock
        self.last_line_at = time.monotonic()
        self._buf_id = None
        self._buf_type = None
        self._buf_data = []

    def close(self):
        try:
            self.conn.close()
        except Exception:
            pass

    def idle_for(self):
        return time.monotonic() - self.last_line_at

    def read(self, idle_limit):
        while True:
            if self.sock is not None:
                try:
                    self.sock.settimeout(max(0.01, idle_limit))
                except OSError:
                    return ("eof", None)
            try:
                line = self.resp.readline()
            except (socket.timeout, TimeoutError):
                return ("timeout", None)
            except (ConnectionError, OSError, ValueError):
                # A timed-out buffered reader can go unusable; that is a stall,
                # not a close (the caller measures the silence).
                return ("timeout", None) if self.idle_for() >= idle_limit * 0.9 else ("eof", None)
            if not line:
                return ("eof", None)
            self.last_line_at = time.monotonic()
            text = line.decode("utf-8", "replace").rstrip("\r\n")
            if text.startswith(":"):
                continue
            if text == "":
                if self._buf_id is None and self._buf_type is None and not self._buf_data:
                    continue
                ev = {"id": self._buf_id, "type": self._buf_type,
                      "data": "\n".join(self._buf_data)}
                self._buf_id = None
                self._buf_type = None
                self._buf_data = []
                return ("event", ev)
            field, _, value = text.partition(":")
            if value.startswith(" "):
                value = value[1:]
            if field == "id":
                self._buf_id = value
            elif field == "event":
                self._buf_type = value
            elif field == "data":
                self._buf_data.append(value)


class AAPAgent:
    """A reference AAP Agent: request, SSE with Last-Event-ID, dedupe, ack, backoff."""

    def __init__(self, base, key, act_for=None, max_wait=65):
        self.base = base.rstrip("/")
        self.key = key
        self.act_for = act_for
        self.max_wait = max_wait
        self.seen = set()
        self.duplicates = 0
        self.retry_waits = []

    def headers(self, extra=None, act_for=True):
        h = {"Authorization": "Bearer " + self.key}
        if act_for and self.act_for:
            h["Act-For"] = self.act_for
        h.update(extra or {})
        return h

    def request(self, method, path, body=None, headers=None, act_for=True,
                timeout=15, retry_rate_limit=True):
        r = http_request(self.base, method, path,
                         headers=self.headers(headers, act_for), body=body, timeout=timeout)
        if retry_rate_limit and r.status == 429:
            delay = self.wait_retry_after(r)
            r = http_request(self.base, method, path,
                             headers=self.headers(headers, act_for), body=body, timeout=timeout)
        return r

    def wait_retry_after(self, resp):
        """Wait at least Retry-After (15.3). Returns the waited seconds, or None."""
        raw = resp.header("Retry-After").strip()
        if not raw:
            return None
        try:
            seconds = float(raw)
        except ValueError:
            return None  # HTTP-date form: not exercised by this suite
        if seconds > self.max_wait:
            sys.stderr.write("  ! Retry-After %.0fs exceeds --max-wait %.0fs; not waiting\n"
                             % (seconds, self.max_wait))
            return None
        started = time.monotonic()
        time.sleep(seconds)
        waited = time.monotonic() - started
        self.retry_waits.append((seconds, waited))
        return waited

    def ack(self, event_id):
        if not event_id:
            return None
        return self.request("POST", "/agent/v1/events/%s/ack"
                            % urllib.parse.quote(event_id, safe=""), act_for=False)

    def handle(self, ev):
        """Dedupe by event id (11.5.4): True when this event is new."""
        eid = ev.get("id")
        if eid and eid in self.seen:
            self.duplicates += 1
            return False
        if eid:
            self.seen.add(eid)
        return True

    def open_stream(self, last_event_id=None, types=None, path="/agent/v1/events/stream",
                    idle_timeout=15):
        q = []
        if types:
            q.append("types=" + urllib.parse.quote(",".join(types)))
        if q:
            path += "?" + "&".join(q)
        headers = self.headers({"Accept": "text/event-stream"}, act_for=False)
        if last_event_id:
            headers["Last-Event-ID"] = str(last_event_id)
        return SSEConn(self.base, path, headers, idle_timeout)

    def follow(self, on_event, path="/agent/v1/events/stream", ping_interval=15,
               last_event_id=None, max_connections=3, max_events=10, max_seconds=6,
               types=None):
        """Stream with reconnection: silence > 2 x ping_interval means dead (11.4.2).

        Returns stats: connections, events, duplicates, silences, delays.
        """
        stats = {"connections": 0, "events": 0, "duplicates": 0, "silences": 0, "delays": []}
        deadline = time.monotonic() + max_seconds
        backoff = 0.05
        last_id = last_event_id
        while stats["connections"] < max_connections and time.monotonic() < deadline:
            stats["connections"] += 1
            conn = self.open_stream(last_event_id=last_id, types=types,
                                    path=path, idle_timeout=max(0.05, 2 * ping_interval))
            try:
                if conn.status != 200:
                    stats["error"] = "stream HTTP %d: %s" % (conn.status, conn.resp.read()[:200])
                    return stats
                silent_since = None
                while time.monotonic() < deadline:
                    kind, ev = conn.read(max(0.05, ping_interval))
                    if kind == "eof":
                        break
                    if kind == "timeout":
                        if silent_since is None:
                            silent_since = time.monotonic()
                        if conn.idle_for() > ping_interval:
                            stats["silences"] += 1
                            break
                        continue
                    silent_since = None
                    if self.handle(ev):
                        stats["events"] += 1
                        if ev.get("id"):
                            last_id = ev["id"]
                        on_event(ev)
                    else:
                        stats["duplicates"] += 1
                    if stats["events"] >= max_events:
                        return stats
            finally:
                conn.close()
            if stats["connections"] >= max_connections:
                break
            delay = min(2.0, backoff) + random.uniform(0, 0.05)
            stats["delays"].append(delay)
            time.sleep(delay)
            backoff *= 2
        return stats


# ---------------------------------------------------------------------------
# Fake SSE / rate-limit server for the Agent-side rows
# ---------------------------------------------------------------------------

class FakeState:
    def __init__(self):
        self.connections = 0
        self.limited_requests = 0


class FakeHandler(BaseHTTPRequestHandler):
    state = None
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def _event(self, eid, etype, data):
        return ("id: %s\nevent: %s\ndata: %s\n\n" % (eid, etype, json.dumps(data))).encode()

    def do_GET(self):
        path = urllib.parse.urlsplit(self.path).path
        if path == "/dup-stream":
            self.state.connections += 1
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "close")
            self.end_headers()
            body = (self._event("0000000001", "agentapp.grant.created", {"user": "u1"})
                    + self._event("0000000001", "agentapp.grant.created", {"user": "u1"}))
            self.wfile.write(body)
            self.wfile.flush()
            self.close_connection = True
            return
        if path == "/silent-stream":
            self.state.connections += 1
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Connection", "close")
            self.end_headers()
            if self.state.connections == 1:
                # Two keepalives, then silence: the Agent must notice within 2 x ping.
                for _ in range(2):
                    self.wfile.write(b": ping\n\n")
                    self.wfile.flush()
                    time.sleep(0.12)
                time.sleep(3)
            else:
                self.wfile.write(self._event("0000000002", "agentapp.grant.created", {"user": "u1"}))
                self.wfile.flush()
                time.sleep(2)
            self.close_connection = True
            return
        if path == "/limited":
            self.state.limited_requests += 1
            if self.state.limited_requests == 1:
                self.send_response(429)
                self.send_header("Retry-After", "1")
                self.send_header("Content-Type", PROBLEM_CT)
                body = json.dumps({"type": "urn:agentapp:problem:rate-limited"}).encode()
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            else:
                body = b'{"ok": true}'
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            return
        self.send_error(404)


def start_fake_server():
    state = FakeState()
    handler = type("BoundFakeHandler", (FakeHandler,), {"state": state})
    server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
    server.daemon_threads = True
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, state, "http://127.0.0.1:%d" % server.server_address[1]


# ---------------------------------------------------------------------------
# Case machinery
# ---------------------------------------------------------------------------

class Ctx:
    def __init__(self, args, vars_):
        self.args = args
        self.vars = vars_
        self.portals = {}
        self.agent = AAPAgent(args.base, vars_.get("agent_key", ""), max_wait=args.max_wait)
        self.fake_base = None

    def portal(self, name):
        if name in self.portals:
            return self.portals[name]
        role = name[len("portal:"):] if name.startswith("portal:") else name
        email, sep, password = (self.vars.get(role + "_portal") or "").partition(":")
        if not sep:
            raise RuntimeError("no portal login configured for %s" % name)
        self.portals[name] = PortalSession(self.args.base, email, password or "password")
        return self.portals[name]


def subst(value, vars_):
    if isinstance(value, str):
        def repl(m):
            key = m.group(1)
            if key not in vars_:
                raise RuntimeError("undefined variable {{%s}}" % key)
            return str(vars_[key])
        return re.sub(r"\{\{\s*([a-zA-Z0-9_.]+)\s*\}\}", repl, value)
    if isinstance(value, list):
        return [subst(v, vars_) for v in value]
    if isinstance(value, dict):
        return {k: subst(v, vars_) for k, v in value.items()}
    return value


def json_path(doc, path):
    if path in ("", "$"):
        return doc
    if path.startswith("$"):
        path = path[1:]
    cur = doc
    for part in re.findall(r"\.([A-Za-z0-9_\-]+)|\[(-?\d+)\]", path):
        key, idx = part
        if key:
            if not isinstance(cur, dict) or key not in cur:
                raise KeyError(path)
            cur = cur[key]
        else:
            cur = cur[int(idx)]
    return cur


def capture(doc, spec):
    """Capture from a response body: a JSON path string or {path, where, field}."""
    if isinstance(spec, str):
        return json_path(doc, spec)
    items = json_path(doc, spec["path"])
    where = spec.get("where") or {}
    field = spec.get("field", "id")
    for item in items:
        if all(str(item.get(k)) == str(v) for k, v in where.items()):
            return json_path(item, "$." + field) if field else item
    raise KeyError("no item in %s matches %s" % (spec["path"], where))


def match_json(expected, actual, path="$"):
    """Return a list of mismatches; "*" matches any non-empty value."""
    problems = []
    if expected == "*":
        if actual is None or actual == "" or actual == [] or actual == {}:
            problems.append("%s is empty (want any value)" % path)
        return problems
    if isinstance(expected, dict):
        if not isinstance(actual, dict):
            return ["%s is not an object: %r" % (path, actual)]
        for k, v in expected.items():
            if k not in actual:
                problems.append("%s.%s missing" % (path, k))
            else:
                problems.extend(match_json(v, actual[k], "%s.%s" % (path, k)))
        return problems
    if isinstance(expected, list):
        if not isinstance(actual, list) or len(actual) < len(expected):
            return ["%s is not a list of >= %d: %r" % (path, len(expected), actual)]
        for i, v in enumerate(expected):
            problems.extend(match_json(v, actual[i], "%s[%d]" % (path, i)))
        return problems
    if expected != actual:
        problems.append("%s = %r (want %r)" % (path, actual, expected))
    return problems


def check_response(expect, resp):
    fails = []
    status = expect.get("status")
    if status is not None:
        allowed = status if isinstance(status, list) else [status]
        if resp.status not in allowed:
            fails.append("status %d (want %s): %s" % (resp.status, allowed, resp.text[:300]))
            return fails  # later checks would only add noise
    ct = expect.get("content_type")
    if ct:
        actual = resp.header("Content-Type").split(";")[0].strip().lower()
        if actual != ct.lower():
            fails.append("Content-Type %r (want %r)" % (actual, ct))
    for name, wanted in (expect.get("headers") or {}).items():
        got = resp.header(name)
        if wanted == "*" and not got:
            fails.append("header %s missing" % name)
        elif wanted != "*" and got != wanted:
            fails.append("header %s = %r (want %r)" % (name, got, wanted))
    doc = resp.json
    if expect.get("json") is not None:
        if doc is None:
            fails.append("body is not JSON: %r" % resp.text[:200])
        else:
            fails.extend(match_json(expect["json"], doc))
    if expect.get("json_not") is not None:
        if doc is not None:
            for m in match_json(expect["json_not"], doc):
                fails.append("must not match: " + m)
    for needle in expect.get("body_contains") or []:
        if needle not in resp.text:
            fails.append("body does not contain %r" % needle)
    for needle in expect.get("body_not_contains") or []:
        if needle in resp.text:
            fails.append("body must not contain %r" % needle)
    for path, needle in (expect.get("json_not_contains") or {}).items():
        if doc is None:
            continue
        try:
            value = json_path(doc, path)
        except (KeyError, IndexError, TypeError):
            continue
        if needle in json.dumps(value, ensure_ascii=False):
            fails.append("%s must not contain %r (got %r)" % (path, needle, value))
    return fails


def send_step(step, ctx):
    req = subst(step["request"], ctx.vars)
    who = step.get("as", "agent")
    method = req.get("method", "GET").upper()
    path = req["path"]
    headers = req.get("headers") or {}
    body = req.get("body")
    repeat = step.get("repeat")
    resp = None
    attempts = 0
    while True:
        attempts += 1
        if who == "agent":
            resp = ctx.agent.request(method, path, body=body, headers=headers,
                                     act_for=step.get("act_for", True),
                                     retry_rate_limit=step.get("retry_rate_limit", True))
        elif who == "none":
            resp = http_request(ctx.args.base, method, path, headers=headers, body=body,
                                timeout=ctx.args.timeout)
        else:
            portal = ctx.portal(who)
            resp = portal.request(method, path, body=body, headers=headers,
                                  timeout=ctx.args.timeout)
        if not repeat or attempts >= repeat.get("times", 1):
            break
        if "until_status" in repeat and resp.status == repeat["until_status"]:
            break
    return resp


def run_steps(case, ctx):
    fails = []
    for i, step in enumerate(case["steps"], 1):
        label = step.get("name") or step["request"]["method"] + " " + step["request"]["path"]
        try:
            resp = send_step(step, ctx)
        except Exception as e:  # noqa: BLE001 - report, do not crash the suite
            return ["step %d (%s) raised %s: %s" % (i, label, type(e).__name__, e)], i
        expect = subst(step.get("expect") or {}, ctx.vars)
        problems = check_response(expect, resp)
        if problems:
            fails.append("step %d (%s): %s" % (i, label, "; ".join(problems)))
            return fails, i
        doc = resp.json
        for name, spec in (step.get("capture") or {}).items():
            try:
                ctx.vars[name] = capture(doc, subst(spec, ctx.vars))
            except Exception as e:  # noqa: BLE001
                fails.append("step %d: capture %s failed: %s" % (i, name, e))
                return fails, i
        for name, header in (step.get("capture_headers") or {}).items():
            value = resp.header(header)
            if not value:
                fails.append("step %d: capture header %s missing" % (i, header))
                return fails, i
            ctx.vars[name] = value
    return fails, None


# ---------------------------------------------------------------------------
# Agent-side scenarios (rows that name the Agent, §20.1)
# ---------------------------------------------------------------------------

def scenario_dedupe(ctx):
    """11.5.4: the Agent ignores an event id it has already handled."""
    agent = AAPAgent(ctx.fake_base, "test-key")
    seen = []
    stats = agent.follow(lambda ev: seen.append(ev), path="/dup-stream",
                         ping_interval=1, max_connections=1, max_events=10, max_seconds=4)
    if stats.get("error"):
        return False, stats["error"]
    if stats["events"] != 1 or stats["duplicates"] != 1:
        return False, "delivered=2 handled=%d duplicates=%d (want 1/1)" % (
            stats["events"], stats["duplicates"])
    return True, "second delivery of id %s dropped" % (seen[0]["id"] if seen else "?")


def scenario_reconnect(ctx):
    """11.4.2: silence > 2 x ping_interval closes the stream and reconnects."""
    agent = AAPAgent(ctx.fake_base, "test-key")
    started = time.monotonic()
    got = []
    stats = agent.follow(lambda ev: got.append(ev), path="/silent-stream",
                         ping_interval=0.15, max_connections=2, max_events=5, max_seconds=8)
    elapsed = time.monotonic() - started
    if stats.get("error"):
        return False, stats["error"]
    if stats["connections"] < 2:
        return False, "no reconnect after silence (%s)" % stats
    if not stats["silences"]:
        return False, "client did not classify the stall as silence: %s" % stats
    if not (0.25 <= elapsed <= 6):
        return False, "reconnect took %.2fs (want 0.3..6s): %s" % (elapsed, stats)
    if not got:
        return False, "reconnected but received no event afterwards"
    return True, "reconnected after %.2fs silence, event %s on connection 2" % (
        elapsed, got[0].get("id"))


def scenario_retry_after(ctx):
    """15.3: the Agent waits at least Retry-After before retrying."""
    agent = AAPAgent(ctx.fake_base, "test-key", max_wait=max(ctx.args.max_wait, 2))
    started = time.monotonic()
    resp = agent.request("GET", "/limited")
    elapsed = time.monotonic() - started
    if not agent.retry_waits:
        return False, "no 429 Retry-After observed"
    if resp.status != 200:
        return False, "retry after wait returned %d" % resp.status
    if elapsed < 1.0:
        return False, "retried after %.2fs, before Retry-After=1s" % elapsed
    return True, "waited %.2fs for Retry-After=1s, then got 200" % elapsed


def scenario_resume(ctx):
    """11.4.3: Last-Event-ID resends the missed events, in order."""
    r = ctx.agent.request("GET", "/agent/v1/events?limit=100", act_for=False)
    if r.status != 200:
        return False, "catch-up GET /agent/v1/events -> %d %s" % (r.status, r.text[:200])
    doc = r.json or {}
    events = doc.get("events") if isinstance(doc, dict) else doc
    if not isinstance(events, list) or len(events) < 2:
        return None, "needs 2+ events in the log; seed the fixtures first (found %s)" % (
            len(events) if isinstance(events, list) else doc)
    first = events[0]["id"]
    expected = [e["id"] for e in events[1:4]]
    conn = ctx.agent.open_stream(last_event_id=first, idle_timeout=5)
    try:
        if conn.status != 200:
            return False, "stream -> %d" % conn.status
        got = []
        deadline = time.monotonic() + 6
        while len(got) < len(expected) and time.monotonic() < deadline:
            kind, ev = conn.read(2)
            if kind != "event":
                break
            got.append(ev["id"])
            ctx.agent.ack(ev["id"])
    finally:
        conn.close()
    if got != expected:
        return False, "resumed ids %s, want %s" % (got, expected)
    return True, "resumed from %s and got %s in order" % (first, ", ".join(got))


def scenario_gap(ctx):
    """11.4.4: resuming from an id older than the log sends stream.gap."""
    conn = ctx.agent.open_stream(last_event_id="conformance-unknown-cursor", idle_timeout=5)
    try:
        if conn.status != 200:
            return False, "stream -> %d" % conn.status
        deadline = time.monotonic() + 6
        while time.monotonic() < deadline:
            kind, ev = conn.read(2)
            if kind != "event":
                break
            if ev.get("type") == "agentapp.stream.gap" or "stream.gap" in (ev.get("data") or ""):
                ctx.agent.ack(ev["id"])
                return True, "got agentapp.stream.gap first"
            return False, "first event was %s, want agentapp.stream.gap" % ev.get("type")
    finally:
        conn.close()
    return False, "no event before the stream went quiet"


def scenario_missed_ack(ctx):
    """11.5.2: an unacked event stays in the catch-up list."""
    ack_deadline = float(ctx.vars.get("ack_deadline") or 10)
    r = ctx.agent.request("GET", "/agent/v1/events?limit=100", act_for=False)
    if r.status != 200:
        return False, "catch-up GET -> %d %s" % (r.status, r.text[:200])
    doc = r.json or {}
    events = (doc.get("events") if isinstance(doc, dict) else doc) or []
    if len(events) < 2:
        return None, "needs 2+ events in the log; seed the fixtures first"
    # Resume from an older id so the stream has an event to deliver, then
    # deliberately do not ack it.
    conn = ctx.agent.open_stream(last_event_id=events[-2]["id"], idle_timeout=5)
    event_id = None
    try:
        if conn.status != 200:
            return False, "stream -> %d" % conn.status
        deadline = time.monotonic() + 6
        while time.monotonic() < deadline and event_id is None:
            kind, ev = conn.read(2)
            if kind == "event" and ev.get("id"):
                event_id = ev["id"]
            elif kind != "event":
                break
    finally:
        conn.close()
    if not event_id:
        return False, "no event arrived to leave unacked"
    time.sleep(min(ack_deadline + 1, 12))
    r = ctx.agent.request("GET", "/agent/v1/events?limit=500", act_for=False)
    if r.status != 200:
        return False, "catch-up GET -> %d %s" % (r.status, r.text[:200])
    doc = r.json or {}
    events = doc.get("events") if isinstance(doc, dict) else doc
    ids = [e.get("id") for e in events or []]
    if event_id not in ids:
        return False, "event %s vanished from the catch-up list" % event_id
    ctx.agent.ack(event_id)  # cleanup
    return True, "event %s still in catch-up after %.0fs without ack" % (event_id, ack_deadline + 1)



def scenario_openapi(ctx):
    """12.1/9.1: OpenAPI 3.1 with x-risk on every operation."""
    r = ctx.agent.request("GET", "/agent/v1/openapi.json", act_for=True)
    if r.status != 200:
        return False, "GET /agent/v1/openapi.json -> %d %s" % (r.status, r.text[:200])
    doc = r.json
    if not isinstance(doc, dict):
        return False, "not a JSON object"
    version = str(doc.get("openapi", ""))
    if not version.startswith("3.1"):
        return False, "openapi = %r (want 3.1.x)" % version
    paths = doc.get("paths") or {}
    if not paths:
        return False, "paths is empty"
    methods = ("get", "post", "put", "patch", "delete", "options", "head", "trace")
    operations = 0
    bad = []
    untrusted = 0
    tool_ops = 0
    for path, item in paths.items():
        for method in methods:
            op = item.get(method)
            if not isinstance(op, dict):
                continue
            operations += 1
            if op.get("x-risk") not in ALLOWED_RISK:
                bad.append("%s %s x-risk=%r" % (method.upper(), path, op.get("x-risk")))
            if "/tools/" in path and "{" in path:
                tool_ops += 1
            if '"x-untrusted"' in json.dumps(op):
                untrusted += 1
    if not operations:
        return False, "no operations in paths"
    if bad:
        return False, "%d operation(s) without a valid x-risk: %s" % (len(bad), "; ".join(bad[:5]))
    if tool_ops == 0:
        return False, "no POST /agent/v1/tools/{name} operation; the agent's tools must be listed"
    detail = "%d operations, all with x-risk; %d tool operation(s)" % (operations, tool_ops)
    if untrusted == 0:
        detail += "; note: no x-untrusted field found (9.2 SHOULD)"
    return True, detail

SCENARIOS = {
    "dedupe": scenario_dedupe,
    "reconnect": scenario_reconnect,
    "retry-after": scenario_retry_after,
    "resume": scenario_resume,
    "gap": scenario_gap,
    "missed-ack": scenario_missed_ack,
    "openapi": scenario_openapi,
}


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

REQUIREMENT_KEYS = {
    "agent_key": "agent_key",
    "owner_agent_key": "owner_agent_key",
    "probe_agent_key": "probe_agent_key",
    "link_external": "link_external",
    "tool_restart": "tool_restart",
    "tool_metric": "tool_metric",
    "portal:shift.lead": "shift.lead_portal",
    "portal:ops.engineer": "ops.engineer_portal",
    "portal:admin": "admin_portal",
}


def load_cases():
    cases = []
    for name in sorted(os.listdir(CASES)):
        if not name.endswith(".json"):
            continue
        with open(os.path.join(CASES, name), encoding="utf-8") as f:
            case = json.load(f)
        case.setdefault("file", name)
        cases.append(case)
    return cases


def missing_requirements(case, vars_):
    missing = []
    for req in case.get("requires") or []:
        key = REQUIREMENT_KEYS.get(req, req)
        if not vars_.get(key):
            missing.append(req)
    return missing


def print_case_result(case, ok, detail):
    tag = "PASS" if ok else ("SKIP" if ok is None else "FAIL")
    role = case.get("role", "application")
    print("%s  %-34s §%-9s %-17s %s" % (tag, case["id"], case.get("section", "?"), role,
                                        case.get("title", "")))
    if detail and (not ok or ok is None):
        print("      %s" % detail)


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--base", default="http://127.0.0.1:8820")
    ap.add_argument("--fixtures", help="fixtures JSON (agent key and fixture ids)")
    ap.add_argument("--agent-key", help="users-audience agent key (agt_...)")
    ap.add_argument("--owner-agent-key", help="owner-audience agent key for §6.7")
    ap.add_argument("--tool-restart", help="full tool name used for the destructive example")
    ap.add_argument("--tool-metric", help="full tool name used for the read example")
    ap.add_argument("--shift-lead", default="shift.lead@example.com:password")
    ap.add_argument("--ops-engineer", default="ops.engineer@example.com:password")
    ap.add_argument("--admin", default="admin@example.com:password")
    ap.add_argument("--only", help="run only cases whose id contains this text")
    ap.add_argument("--list", action="store_true", help="list cases and exit")
    ap.add_argument("--self-test", action="store_true", help="run only Agent-side local scenarios")
    ap.add_argument("--verbose", action="store_true")
    ap.add_argument("--timeout", type=float, default=10)
    ap.add_argument("--max-wait", type=float, default=65,
                    help="largest Retry-After the reference Agent will honour")
    args = ap.parse_args(argv)

    cases = load_cases()
    if args.list:
        for c in cases:
            print("%-34s §%-9s %-17s %s" % (c["id"], c.get("section", "?"),
                                            c.get("role", "application"), c.get("title", "")))
        return 0

    vars_ = {
        "base": args.base.rstrip("/"),
        "shift.lead_portal": args.shift_lead,
        "ops.engineer_portal": args.ops_engineer,
        "admin_portal": args.admin,
        "shift_lead_email": args.shift_lead.split(":")[0],
        "ops_engineer_email": args.ops_engineer.split(":")[0],
        "admin_email": args.admin.split(":")[0],
        "run_id": uuid.uuid4().hex[:8],
    }
    if args.fixtures:
        with open(args.fixtures, encoding="utf-8") as f:
            fx = json.load(f)
        vars_.update({k: v for k, v in fx.items() if v is not None})
        for key in ("restart", "metric"):
            if (fx.get("tools") or {}).get(key):
                vars_.setdefault("tool_" + key, fx["tools"][key])
    for name in ("agent_key", "owner_agent_key", "tool_restart", "tool_metric"):
        value = getattr(args, name)
        if value:
            vars_[name] = value
    if vars_.get("agent_key") and "agent_id" not in vars_:
        try:
            me = http_request(args.base, "GET", "/agent/v1/me",
                              headers={"Authorization": "Bearer " + vars_["agent_key"],
                                       "Act-For": vars_.get("ops_engineer_email", "")})
            if me.status == 200 and me.json:
                doc = me.json
                vars_["agent_id"] = (doc.get("agent") or doc).get("id")
        except OSError as e:
            print("! cannot reach %s: %s" % (args.base, e))
    # Published parameters keep the Agent's timers honest (18).
    try:
        disc = http_request(args.base, "GET", "/.well-known/agent-app.json")
    except OSError:
        disc = None
    if disc and disc.status == 200 and disc.json:
        params = disc.json.get("parameters") or {}
        for key in ("ping_interval", "ack_deadline", "missed_acks_limit",
                    "event_retention", "proposal_expiry", "idempotency_retention"):
            if key in params:
                vars_["param_" + key] = params[key]
        for key in ("ping_interval", "ack_deadline"):
            if key in params:
                vars_.setdefault(key, parse_duration(params[key]))

    ctx = Ctx(args, vars_)
    server, _state, fake = start_fake_server()
    ctx.fake_base = fake
    try:
        selected = []
        for c in cases:
            if args.only and args.only not in c["id"]:
                continue
            if args.self_test and c.get("scenario") not in ("dedupe", "reconnect", "retry-after"):
                continue
            selected.append(c)
        if not selected:
            print("no cases matched")
            return 2

        passed = failed = skipped = 0
        for case in selected:
            missing = missing_requirements(case, vars_)
            if missing:
                print_case_result(case, None, "missing fixtures: " + ", ".join(missing))
                skipped += 1
                continue
            driver = case.get("driver", "steps")
            if driver == "steps":
                fails, _ = run_steps(case, ctx)
                ok = not fails
                detail = "; ".join(fails)
            elif driver == "scenario":
                fn = SCENARIOS[case["scenario"]]
                try:
                    ok, detail = fn(ctx)
                except Exception as e:  # noqa: BLE001
                    ok, detail = False, "%s: %s" % (type(e).__name__, e)
            else:
                ok, detail = False, "unknown driver %r" % driver
            print_case_result(case, ok, detail)
            if ok is None:
                skipped += 1
            elif ok:
                passed += 1
            else:
                failed += 1
                if args.verbose:
                    print("      case file: %s" % case["file"])
            if case.get("cooldown") and ok:
                time.sleep(min(float(case["cooldown"]), args.max_wait))
        print("\n%d passed, %d failed, %d skipped" % (passed, failed, skipped))
        return 1 if failed else 0
    finally:
        server.shutdown()


def parse_duration(value):
    """'15s', '30m', '72h', 15 -> seconds."""
    if isinstance(value, (int, float)):
        return float(value)
    m = re.match(r"^\s*([0-9.]+)\s*(ms|s|m|h)?\s*$", str(value))
    if not m:
        return value
    n = float(m.group(1))
    unit = m.group(2) or "s"
    return n * {"ms": 0.001, "s": 1, "m": 60, "h": 3600}[unit]


if __name__ == "__main__":
    sys.exit(main())
