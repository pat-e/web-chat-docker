"""Small admin page for DockerChat (local addition, not upstream).
Open to everyone; set ADMIN_PASSWORD in .env to require HTTP Basic auth (user 'admin')."""
import os, re, hmac
from functools import wraps
from flask import request, Response, render_template_string, redirect, url_for, flash
from app import app, db, socketio, Room, Message, User, active_users

ADMIN_USER = os.environ.get("ADMIN_USER", "admin")
ADMIN_PASSWORD = os.environ.get("ADMIN_PASSWORD", "")
ROOM_RE = re.compile(r"^[a-z0-9_-]{1,30}$")
DEFAULT_ROOMS = [("general", "General discussion"), ("random", "Random chat"),
                 ("tech", "Technology discussion"), ("gaming", "Gaming chat")]

def requires_auth(f):
    @wraps(f)
    def wrapper(*a, **kw):
        if not ADMIN_PASSWORD:  # no password set: open to everyone on the LAN
            return f(*a, **kw)
        auth = request.authorization
        ok = (auth and
              hmac.compare_digest(auth.username or "", ADMIN_USER) and
              hmac.compare_digest(auth.password or "", ADMIN_PASSWORD))
        if not ok:
            return Response("Login required", 401, {"WWW-Authenticate": 'Basic realm="chat admin"'})
        return f(*a, **kw)
    return wrapper

def notify():
    socketio.emit("rooms_changed", {})

PAGE = """<!doctype html><html><head><meta charset="utf-8"><title>Chat admin</title>
<style>body{font-family:sans-serif;max-width:760px;margin:2em auto;padding:0 1em;background:#1e1f22;color:#ddd}
table{width:100%;border-collapse:collapse}td,th{padding:.5em;border-bottom:1px solid #444;text-align:left}
button{padding:.35em .8em;cursor:pointer}.danger{background:#a33;color:#fff;border:0}
input{padding:.35em}.msg{background:#2b3a2b;padding:.6em;margin:1em 0}.err{background:#4a2626}
a{color:#8ab4f8}</style></head><body>
<h1>Chat admin</h1><p><a href="/">Back to chat</a></p>
{% with msgs = get_flashed_messages(with_categories=true) %}{% for cat, m in msgs %}
<div class="msg {{ 'err' if cat=='error' }}">{{ m }}</div>{% endfor %}{% endwith %}
<h2>Rooms</h2><table><tr><th>Room</th><th>Description</th><th>Messages</th><th></th></tr>
{% for r, n in rooms %}<tr><td>#{{ r.name }}</td><td>{{ r.description or '' }}</td><td>{{ n }}</td><td>
<form method="post" action="{{ url_for('admin_clear', name=r.name) }}" style="display:inline" onsubmit="return confirm('Delete all messages in #{{ r.name }}?')"><button>Clean</button></form>
{% if rooms|length > 1 %}<form method="post" action="{{ url_for('admin_delete', name=r.name) }}" style="display:inline" onsubmit="return confirm('Delete room #{{ r.name }} and its messages?')"><button class="danger">Delete</button></form>{% endif %}
</td></tr>{% endfor %}</table>
<h2>Create room</h2><form method="post" action="{{ url_for('admin_create') }}">
<input name="name" placeholder="name (a-z, 0-9, - _)" required maxlength="30" pattern="[a-z0-9_-]{1,30}">
<input name="description" placeholder="description" maxlength="200"> <button>Create</button></form>
<h2>Reset</h2><p>Deletes every message, room and user and recreates the four default rooms, like a fresh install.</p>
<form method="post" action="{{ url_for('admin_reset') }}" onsubmit="return confirm('Really reset the whole chat? This cannot be undone.')"><button class="danger">Reset chat</button></form>
</body></html>"""

@app.route("/admin")
@requires_auth
def admin_index():
    rooms = [(r, Message.query.filter_by(room=r.name, is_private=False).count())
             for r in Room.query.order_by(Room.name).all()]
    return render_template_string(PAGE, rooms=rooms)

@app.route("/admin/rooms", methods=["POST"])
@requires_auth
def admin_create():
    name = (request.form.get("name") or "").strip().lower()
    desc = (request.form.get("description") or "").strip()[:200]
    if not ROOM_RE.match(name):
        flash("Room names may only use a-z, 0-9, - and _ (max 30).", "error")
    elif Room.query.filter_by(name=name).first():
        flash(f"#{name} already exists.", "error")
    else:
        db.session.add(Room(name=name, description=desc)); db.session.commit()
        notify(); flash(f"Created #{name}.", "ok")
    return redirect(url_for("admin_index"))

@app.route("/admin/rooms/<name>/clear", methods=["POST"])
@requires_auth
def admin_clear(name):
    n = Message.query.filter_by(room=name).delete(); db.session.commit()
    notify(); flash(f"Deleted {n} messages from #{name}.", "ok")
    return redirect(url_for("admin_index"))

@app.route("/admin/rooms/<name>/delete", methods=["POST"])
@requires_auth
def admin_delete(name):
    room = Room.query.filter_by(name=name).first()
    if not room:
        flash(f"#{name} doesn't exist.", "error")
    elif Room.query.count() <= 1:
        flash("You can't delete the last room.", "error")
    else:
        Message.query.filter_by(room=name).delete()
        db.session.delete(room); db.session.commit()
        notify(); flash(f"Deleted #{name}.", "ok")
    return redirect(url_for("admin_index"))

@app.route("/admin/reset", methods=["POST"])
@requires_auth
def admin_reset():
    db.session.remove(); db.drop_all(); db.create_all()
    for n, d in DEFAULT_ROOMS:
        db.session.add(Room(name=n, description=d))
    db.session.commit()
    notify(); flash("Chat reset to a fresh install.", "ok")
    return redirect(url_for("admin_index"))
