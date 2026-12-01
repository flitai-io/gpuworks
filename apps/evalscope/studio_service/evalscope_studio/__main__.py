import sys

from .cli import main

# Guarded: spawn children re-import the main module as __mp_main__ and must not start a server.
if __name__ == '__main__':
    sys.exit(main())
