"""Verify the pinned Git tree without following workspace symlinks (Linux)."""

import hashlib
import os
import stat


def verify_workspace(root: str, manifest: dict) -> None:
    files = {}
    dirs = set()
    for entry in manifest["files"]:
        path = entry["path"]
        parts = path.split("/")
        if (not path or "\\" in path or "\0" in path
                or any(p in ("", ".", "..", ".git") for p in parts)
                or path in files or entry["mode"] not in ("100644", "100755", "120000")):
            raise ValueError("content_mismatch")
        files[path] = entry
        dirs.update("/".join(parts[:i]) for i in range(1, len(parts)))

    def walk(fd, prefix):
        for name in os.listdir(fd):
            if not prefix and name == ".git":
                continue
            path = prefix + name
            info = os.stat(name, dir_fd=fd, follow_symlinks=False)
            if stat.S_ISDIR(info.st_mode):
                if path not in dirs:
                    raise ValueError("content_mismatch")
                child = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
                try:
                    dirs.remove(path)
                    walk(child, path + "/")
                finally:
                    os.close(child)
                continue
            entry = files.pop(path, None)
            if entry is None:
                raise ValueError("content_mismatch")
            if entry["mode"] == "120000":
                if not stat.S_ISLNK(info.st_mode):
                    raise ValueError("content_mismatch")
                digest = hashlib.sha256(os.fsencode(os.readlink(name, dir_fd=fd))).hexdigest()
            else:
                child = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
                with os.fdopen(child, "rb") as stream:
                    info = os.fstat(stream.fileno())
                    if (not stat.S_ISREG(info.st_mode)
                            or bool(info.st_mode & 0o111) != (entry["mode"] == "100755")):
                        raise ValueError("content_mismatch")
                    digest = hashlib.file_digest(stream, "sha256").hexdigest()
            if digest != entry["sha256"]:
                raise ValueError("content_mismatch")

    fd = os.open(root, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        walk(fd, "")
        if files or dirs:
            raise ValueError("content_mismatch")
    finally:
        os.close(fd)
