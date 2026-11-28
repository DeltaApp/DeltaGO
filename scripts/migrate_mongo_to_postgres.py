#!/usr/bin/env python3
"""Import a mongodump of the original (TypeScript/MongoDB) Delta into the Go server's PostgreSQL.

    pip install pymongo psycopg2-binary
    mongodump --db delta --out dump            # on the old server
    ./scripts/migrate_mongo_to_postgres.py dump/delta --database-url "$DATABASE_URL"

Start the Go server once first (or run internal/store/migrations/*.sql) so the tables exist.
The dump directory must contain users.bson, guilds.bson, channels.bson and messages.bson.
No MongoDB server is needed: the .bson files are read directly.

What it does
  * users, guilds, guild members, channels, channel members, messages and read receipts
  * ObjectId links become the string ids the API uses (message.author -> users.id,
    guild.channels -> channels.guild_id, channel.stickyMessage -> channels.sticky_message_id)
  * channels that no guild lists are treated as direct-message channels (guild_id NULL, type 0)
  * old auth tokens are dropped: the Go server signs tokens differently, so everyone logs in
    again (passwords are bcrypt hashes and carry over unchanged)
  * rows that point at something missing (orphan messages, unknown members) are skipped and counted

Everything runs in one transaction; --dry-run rolls it back. The target tables must be empty
unless you pass --force (which truncates them first).
"""
import argparse
import json
import os
import sys

try:
    import bson
    import psycopg2
    from psycopg2.extras import Json, execute_values
except ImportError:
    sys.exit("missing dependencies: pip install pymongo psycopg2-binary")

BATCH = 2000
CHANNEL_PUBLIC = 1  # permissions bit 0


def read(dump, name):
    path = os.path.join(dump, name + ".bson")
    if not os.path.exists(path):
        sys.exit(f"{path} not found")
    with open(path, "rb") as f:
        yield from bson.decode_file_iter(f, codec_options=bson.codec_options.CodecOptions(tz_aware=True))


def oid(v):
    return str(v) if v is not None else None


def clean(v):
    """Make a BSON value JSON-safe (ObjectId -> str, datetime -> ISO, drop embedded _id)."""
    if isinstance(v, dict):
        return {k: clean(x) for k, x in v.items() if k != "_id"}
    if isinstance(v, (list, tuple)):
        return [clean(x) for x in v]
    if hasattr(v, "isoformat"):
        return v.isoformat()
    if isinstance(v, bson.ObjectId):
        return str(v)
    return v


def flush(cur, sql, rows, template=None):
    if rows:
        execute_values(cur, sql, rows, template=template, page_size=BATCH)
        rows.clear()


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("dump", help="directory with users.bson, guilds.bson, channels.bson, messages.bson")
    ap.add_argument("--database-url", default=os.environ.get("DATABASE_URL"), help="default: $DATABASE_URL")
    ap.add_argument("--dry-run", action="store_true", help="do everything, then roll back")
    ap.add_argument("--force", action="store_true", help="truncate the target tables first")
    a = ap.parse_args()
    if not a.database_url:
        sys.exit("give --database-url or set DATABASE_URL")

    conn = psycopg2.connect(a.database_url)
    cur = conn.cursor()
    skipped = {}

    def skip(why):
        skipped[why] = skipped.get(why, 0) + 1

    cur.execute("SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM messages)")
    if cur.fetchone()[0]:
        if not a.force:
            sys.exit("target already has users or messages; use --force to truncate them first")
        cur.execute("TRUNCATE users, guilds, guild_members, channels, channel_members, messages, message_reads CASCADE")

    # ---- users -----------------------------------------------------------
    user_oid, users, rows = {}, set(), []
    for d in read(a.dump, "users"):
        uid = d.get("id")
        if not uid or not d.get("username") or not d.get("handle") or not d.get("password"):
            skip("users without id/username/handle/password")
            continue
        if uid in users:
            skip("duplicate users")
            continue
        users.add(uid)
        user_oid[oid(d["_id"])] = uid
        rows.append((uid, d["username"], d["handle"], d.get("avatar") or "", int(d.get("roles") or 0),
                     d["password"], bool(d.get("disabled")), bool(d.get("deleted")),
                     bool(d.get("bot")), bool(d.get("system"))))
        if len(rows) >= BATCH:
            flush(cur, "INSERT INTO users (id,username,handle,avatar,roles,password,disabled,deleted,bot,system) VALUES %s", rows)
    flush(cur, "INSERT INTO users (id,username,handle,avatar,roles,password,disabled,deleted,bot,system) VALUES %s", rows)
    print(f"users:    {len(users)}")

    # ---- guilds (+ which channel belongs to which guild) -------------------
    channel_guild, guilds, member_rows, rows = {}, set(), [], []
    for d in read(a.dump, "guilds"):
        gid = d.get("id")
        if not gid or d.get("ownerId") not in users:
            skip("guilds without id or with an unknown owner")
            continue
        guilds.add(gid)
        rows.append((gid, d.get("name") or gid, d.get("icon") or None, d["ownerId"], bool(d.get("deleted"))))
        for c in d.get("channels") or []:
            channel_guild[oid(c)] = gid
        for m in set(d.get("members") or []):
            if m in users:
                member_rows.append((gid, m))
            else:
                skip("guild members that are not users")
    flush(cur, "INSERT INTO guilds (id,name,icon,owner_id,deleted) VALUES %s", rows)
    flush(cur, "INSERT INTO guild_members (guild_id,user_id) VALUES %s ON CONFLICT DO NOTHING", member_rows)
    print(f"guilds:   {len(guilds)}")

    # ---- channels --------------------------------------------------------
    channels, chan_oid, sticky, rows, cm_rows = set(), {}, {}, [], []
    for d in read(a.dump, "channels"):
        cid = d.get("id")
        if not cid:
            skip("channels without id")
            continue
        gid = channel_guild.get(oid(d["_id"]))
        dm = gid is None
        perms = d.get("permissions")
        if perms is None:
            perms = 0 if dm else CHANNEL_PUBLIC
        channels.add(cid)
        chan_oid[oid(d["_id"])] = cid
        if d.get("stickyMessage"):
            sticky[cid] = oid(d["stickyMessage"])
        rows.append((cid, gid, d.get("name") or cid, 0 if dm else 1, int(perms), int(d.get("messages") or 0)))
        for m in set(d.get("members") or []):
            if m in users:
                cm_rows.append((cid, m))
            else:
                skip("channel members that are not users")
    flush(cur, "INSERT INTO channels (id,guild_id,name,type,permissions,messages) VALUES %s", rows)
    flush(cur, "INSERT INTO channel_members (channel_id,user_id) VALUES %s ON CONFLICT DO NOTHING", cm_rows)
    print(f"channels: {len(channels)}")

    # ---- messages + read receipts ----------------------------------------
    msg_oid, rows, reads, n = {}, [], [], 0
    sql = ("INSERT INTO messages (id,channel_id,guild_id,author_id,content,embeds,system,ephemeral,mentions,created_at) "
           "VALUES %s ON CONFLICT DO NOTHING")
    for d in read(a.dump, "messages"):
        mid, cid, author = d.get("id"), d.get("channelId"), user_oid.get(oid(d.get("author")))
        if not mid or cid not in channels or author is None:
            skip("orphan messages (no id, channel or author)")
            continue
        msg_oid[oid(d["_id"])] = mid
        rows.append((mid, cid, d.get("guildId") or None, author, d.get("content") or "",
                     Json(clean(d.get("embeds") or [])), bool(d.get("system")), bool(d.get("ephemeral")),
                     Json(clean(d.get("mentions") or {})), d.get("createdAt")))
        for u in set(d.get("readBy") or []):
            if u in users:
                reads.append((mid, u))
        n += 1
        if len(rows) >= BATCH:
            flush(cur, sql, rows, "(%s,%s,%s,%s,%s,%s,%s,%s,%s,COALESCE(%s, now()))")
            flush(cur, "INSERT INTO message_reads (message_id,user_id) VALUES %s ON CONFLICT DO NOTHING", reads)
    flush(cur, sql, rows, "(%s,%s,%s,%s,%s,%s,%s,%s,%s,COALESCE(%s, now()))")
    flush(cur, "INSERT INTO message_reads (message_id,user_id) VALUES %s ON CONFLICT DO NOTHING", reads)
    print(f"messages: {n}")

    # sticky messages need the messages to exist first
    for cid, m_oid in sticky.items():
        mid = msg_oid.get(m_oid)
        if mid:
            cur.execute("UPDATE channels SET sticky_message_id = %s WHERE id = %s", (mid, cid))
        else:
            skip("sticky messages that no longer exist")

    for why, c in sorted(skipped.items()):
        print(f"skipped:  {c} {why}")

    if a.dry_run:
        conn.rollback()
        print("dry run: rolled back, nothing was written")
    else:
        conn.commit()
        print("done: committed")


if __name__ == "__main__":
    main()
