#!/usr/bin/env python3
"""SLIRP guestfwd stdin/stdout relay to one explicit loopback broker port.

Uses the host Python already required by the launcher, so an offline node does
not need to install netcat. Each direction has at most one 64 KiB buffer.
"""
import argparse
import os
import socket
import threading


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--port', type=int, required=True)
    args = p.parse_args()
    if not 1024 <= args.port <= 65535:
        p.error('broker port must be 1024..65535')
    with socket.create_connection(('127.0.0.1', args.port), timeout=10) as connection:
        connection.settimeout(300)

        def upload():
            try:
                while block := os.read(0, 65536):
                    connection.sendall(block)
                connection.shutdown(socket.SHUT_WR)
            except OSError:
                # Closing both halves releases the reader on upload failure.
                try:
                    connection.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass

        # Use unbuffered OS reads: a peer close may terminate while stdin is
        # still open; no daemon thread may retain a Python buffered-I/O lock.
        threading.Thread(target=upload, daemon=True).start()
        while block := connection.recv(65536):
            view = memoryview(block)
            while view:
                view = view[os.write(1, view):]


if __name__ == '__main__':
    main()
