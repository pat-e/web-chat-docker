# Make the browser follow room changes made in /admin
p = "templates/index.html"; s = open(p).read()
a = "socket.on('message', (data) => {"
assert s.count(a) == 1
s = s.replace(a, "socket.on('rooms_changed', () => { document.getElementById('chatMessages').innerHTML = ''; loadRooms(); loadMessages(currentRoom); });\n            " + a)
b = "const rooms = await response.json();"
assert s.count(b) == 1
s = s.replace(b, b + "\n            if (rooms.length && !rooms.some(r => r.name === currentRoom)) { switchRoom(rooms[0].name); return; }")
open(p, "w").write(s)

# Quick link to /admin at the bottom of the sidebar
s = open(p).read()
c = """            <div class="users-section">
                <div class="section-title"><i class="fas fa-users"></i> Online Users</div>
                <div id="usersList"></div>
            </div>
"""
assert s.count(c) == 1
s = s.replace(c, c + """
            <a class="admin-link" href="/admin"><i class="fas fa-cog"></i> Admin</a>
""")
css = "        .rooms-section, .users-section {"
assert s.count(css) == 1
s = s.replace(css, """        .admin-link {
            margin-top: auto;
            padding: 15px 20px;
            color: #95a5a6;
            text-decoration: none;
            font-size: 14px;
            border-top: 1px solid #1a252f;
        }

        .admin-link:hover {
            color: #fff;
            background: #34495e;
        }

""" + css)
open(p, "w").write(s)
