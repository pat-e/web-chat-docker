# Entry point: upstream app plus local admin page
from app import app, socketio
import admin  # noqa: F401  registers /admin routes
socketio.run(app, host="0.0.0.0", port=5000, debug=False)
