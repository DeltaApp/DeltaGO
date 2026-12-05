#!/usr/bin/env python3
"""End-to-end checks for sessions and short-lived tokens (stdlib only).

    python3 scripts/e2e_sessions.py [--base http://localhost:7831] [--origin https://app.example.com]

Run it against a server started with a scratch database. It registers one user.
Register is limited to 10 per minute per IP, so wait about a minute between runs.
Without --origin the cookie-mode checks are skipped; with it, start the server with
AUTH_ALLOWED_ORIGINS=<that origin> (and AUTH_COOKIE_SECURE=false if it runs on plain http).
The reuse check waits 11 seconds for the 10 second grace period to pass.
"""
import argparse, http.client, json, secrets, sys, time
from urllib.parse import urlparse

ap = argparse.ArgumentParser()
ap.add_argument("--base", default="http://localhost:7831")
ap.add_argument("--origin", default="")
args = ap.parse_args()
u = urlparse(args.base)
passed = failed = 0


def call(method, path, body=None, headers=None, raw=None):
    conn = http.client.HTTPConnection(u.hostname, u.port or 80, timeout=15)
    h = dict(headers or {})
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        h["Content-Type"] = "application/json"
    conn.request(method, "/v1" + path, body=data, headers=h)
    r = conn.getresponse()
    text = r.read().decode()
    conn.close()
    try:
        js = json.loads(text) if text else None
    except ValueError:
        js = None
    return r.status, r, js


def check(name, cond, detail=""):
    global passed, failed
    if cond:
        passed += 1
        print("ok   ", name)
    else:
        failed += 1
        print("FAIL ", name, detail)


def bearer(tok):
    return {"Authorization": "Bearer " + tok}


name = "e2e" + secrets.token_hex(4)
pw = "pw-" + secrets.token_hex(6)

# --- register in token mode
st, r, js = call("POST", "/auth/register", {"username": name, "password": pw, "session": "token"})
check("register(session=token) -> 201", st == 201, (st, js))
js = js or {}
acc, r1 = js.get("accessToken", ""), js.get("refreshToken", "")
check("response has accessToken, refreshToken dr1_..., expiresIn, no legacy token",
      acc and r1.startswith("dr1_") and isinstance(js.get("expiresIn"), int) and "token" not in js, js)
check("token responses are no-store", r.getheader("Cache-Control") == "no-store")
st, _, me = call("GET", "/users/@me", headers=bearer(acc))
check("access token works on /users/@me", st == 200, st)
st, _, ss = call("GET", "/auth/sessions", headers=bearer(acc))
check("sessions list has one current session", st == 200 and len(ss["sessions"]) == 1 and ss["sessions"][0]["current"], ss)

# --- rotation, grace replay, reuse
st, _, a = call("POST", "/auth/refresh", {"refreshToken": r1})
check("refresh -> 200 with a new refresh token", st == 200 and a["refreshToken"] != r1, (st, a))
r2 = a["refreshToken"]
st, _, _ = call("GET", "/users/@me", headers=bearer(a["accessToken"]))
check("new access token works", st == 200)
st, _, b = call("POST", "/auth/refresh", {"refreshToken": r1})
check("retry of the old token within the grace period returns the SAME new token", st == 200 and b.get("refreshToken") == r2, (st, b))
st, _, c = call("POST", "/auth/refresh", {"refreshToken": r2})
check("current token refreshes again", st == 200 and c["refreshToken"] not in (r1, r2), (st, c))
r3 = c["refreshToken"]
time.sleep(11)
st, _, _ = call("POST", "/auth/refresh", {"refreshToken": r1})
check("old token after the grace period -> 401 (reuse)", st == 401, st)
st, _, _ = call("POST", "/auth/refresh", {"refreshToken": r3})
check("...and the whole session is now revoked", st == 401, st)

# --- login, logout, sessions management
def login(mode="token"):
    st, _, js = call("POST", "/auth/login", {"username": name, "password": pw, "session": mode})
    return st, js or {}

st, s1 = login()
st2, s2 = login()
check("two logins -> two sessions", st == 200 and st2 == 200 and s1["sessionId"] != s2["sessionId"])
_, _, ss = call("GET", "/auth/sessions", headers=bearer(s1["accessToken"]))
ids = {x["id"]: x["current"] for x in ss["sessions"]}
check("list shows both, current marked", set(ids) == {s1["sessionId"], s2["sessionId"]} and ids[s1["sessionId"]] and not ids[s2["sessionId"]], ss)
st, _, _ = call("DELETE", "/auth/sessions/" + s2["sessionId"], headers=bearer(s1["accessToken"]))
check("revoke another session -> 204", st == 204, st)
st, _, _ = call("POST", "/auth/refresh", {"refreshToken": s2["refreshToken"]})
check("revoked session cannot refresh", st == 401, st)
st, _, _ = call("DELETE", "/auth/sessions/" + s2["sessionId"], headers=bearer(s1["accessToken"]))
check("revoking it again -> 404", st == 404, st)
st, _, _ = call("POST", "/auth/logout", {"refreshToken": s1["refreshToken"]})
check("logout -> 204", st == 204, st)
st, _, _ = call("POST", "/auth/refresh", {"refreshToken": s1["refreshToken"]})
check("refresh after logout -> 401", st == 401, st)
st, _, _ = call("POST", "/auth/logout", {"refreshToken": "dr1_" + "x" * 43})
check("logout with an unknown token is still 204", st == 204, st)

# --- bad input
st, _, _ = login("bogus")
check('session="bogus" -> 400', st == 400, st)
st, _, _ = call("POST", "/auth/refresh", {"refreshToken": "junk"})
check("junk refresh token -> 401", st == 401, st)
st, _, _ = call("POST", "/auth/refresh")
check("refresh with nothing -> 401", st == 401, st)

# --- legacy compatibility (needs AUTH_LEGACY_TOKENS=true, the default)
st, _, js = call("POST", "/auth/login", {"username": name, "password": pw})
if st == 200:
    check("legacy login still returns {token}", "token" in js and "accessToken" not in js, js)
    st, _, _ = call("GET", "/users/@me", headers=bearer(js["token"]))
    check("legacy token still works", st == 200, st)
else:
    check("legacy login refused (AUTH_LEGACY_TOKENS=false?)", st == 400, st)

# --- cookie mode and CORS
if args.origin:
    h = {"Origin": args.origin, "X-Delta-CSRF": "1"}
    body = {"username": name, "password": pw, "session": "cookie"}
    st, r, js = call("POST", "/auth/login", body, h)
    check("cookie login -> 200, accessToken, no refreshToken in body", st == 200 and js.get("accessToken") and "refreshToken" not in js, (st, js))
    sc = r.getheader("Set-Cookie") or ""
    check("Set-Cookie is HttpOnly, SameSite, scoped to /v1/auth", "HttpOnly" in sc and "SameSite=" in sc and "Path=/v1/auth" in sc, sc)
    cookie = sc.split(";")[0]
    check("CORS: credentials allowed for the listed origin", r.getheader("Access-Control-Allow-Credentials") == "true")
    st, _, _ = call("POST", "/auth/login", body, {"Origin": args.origin})
    check("cookie login without X-Delta-CSRF -> 403", st == 403, st)
    st, _, _ = call("POST", "/auth/login", body, {"Origin": "https://evil.example.net", "X-Delta-CSRF": "1"})
    check("cookie login from an unlisted origin -> 403", st == 403, st)
    st, r, js = call("POST", "/auth/refresh", None, {**h, "Cookie": cookie})
    check("cookie refresh -> 200 and a new cookie", st == 200 and js.get("accessToken") and "Set-Cookie" in dict(r.getheaders()), (st, js))
    new_cookie = (r.getheader("Set-Cookie") or "").split(";")[0]
    check("cookie value rotated", new_cookie and new_cookie != cookie)
    st, _, _ = call("POST", "/auth/refresh", None, {"Origin": args.origin, "Cookie": new_cookie})
    check("cookie refresh without X-Delta-CSRF -> 403", st == 403, st)
    st, _, _ = call("POST", "/auth/refresh", None, {"Origin": "https://evil.example.net", "X-Delta-CSRF": "1", "Cookie": new_cookie})
    check("cookie refresh from an unlisted origin -> 403", st == 403, st)
    st, _, _ = call("POST", "/auth/refresh", {"refreshToken": new_cookie.split("=", 1)[1]})
    check("a cookie-session token presented in the body is refused", st == 401, st)
    st, r, _ = call("POST", "/auth/logout", None, {**h, "Cookie": new_cookie})
    cleared = r.getheader("Set-Cookie") or ""
    check("cookie logout -> 204 and the cookie is cleared", st == 204 and ("Max-Age=0" in cleared or "expires=" in cleared.lower()), (st, cleared))
    st, _, _ = call("POST", "/auth/refresh", None, {**h, "Cookie": new_cookie})
    check("cookie refresh after logout -> 401", st == 401, st)
    st, r, _ = call("OPTIONS", "/auth/refresh", None, {"Origin": "https://evil.example.net", "Access-Control-Request-Method": "POST"})
    check("CORS: no credentials for an unlisted origin", r.getheader("Access-Control-Allow-Credentials") is None)
else:
    st, _, _ = call("POST", "/auth/login", {"username": name, "password": pw, "session": "cookie"}, {"X-Delta-CSRF": "1"})
    print("skip  cookie-mode checks (pass --origin); cookie login without a configured origin ->", st, "(400 expected when the server has no AUTH_ALLOWED_ORIGINS)")

print("\n%d passed, %d failed" % (passed, failed))
sys.exit(1 if failed else 0)
