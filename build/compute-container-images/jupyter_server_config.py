# Read by every Jupyter server in the container.
from pathlib import Path

c = get_config()  # noqa: F821 (traitlets provides it)

# Without a password a server the user starts keeps Jupyter's own token.
_file = Path("/etc/gpuworks/access/web_password_hash")
_hash = _file.read_text().strip() if _file.exists() else ""
if _hash:
    # "argon2:" is how Jupyter names the scheme; the rest is the platform's hash.
    c.PasswordIdentityProvider.hashed_password = "argon2:" + _hash
    c.PasswordIdentityProvider.password_required = True
    c.PasswordIdentityProvider.allow_password_change = False
    c.IdentityProvider.token = ""
c.ServerApp.allow_remote_access = True
# A trash directory would hide deleted files on the data volume and fill it.
c.FileContentsManager.delete_to_trash = False
c.ServerApp.terminado_settings = {"shell_command": ["/bin/bash", "-l"]}
