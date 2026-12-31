"""Drop clean page-cache pages of the loaded weight files.

GB10 has one memory pool: pages left over from reading the weights compete with
the engine's KV cache until the kernel reclaims them.
"""
import os
import sys

released = 0
for root in sys.argv[1:]:
    for folder, _, names in os.walk(root, followlinks=True):
        for name in names:
            try:
                fd = os.open(os.path.join(folder, name), os.O_RDONLY)
            except OSError:
                continue
            try:
                os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
                released += 1
            except OSError:
                pass
            finally:
                os.close(fd)
print(f"aldrise-serve: asked the kernel to drop cached pages of {released} files")
