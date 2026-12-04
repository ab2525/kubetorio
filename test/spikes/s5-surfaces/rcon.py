#!/usr/bin/env python3
"""Tiny Source RCON client for the S5 spike. Not part of the product."""
import socket
import struct
import sys
import time

TYPE_AUTH_RESPONSE = 2
TYPE_EXEC = 2
TYPE_RESPONSE = 0


def packet(pid, ptype, body):
    payload = struct.pack("<ii", pid, ptype) + body.encode("utf-8") + b"\x00\x00"
    return struct.pack("<i", len(payload)) + payload


def read_exact(sock, n):
    data = b""
    while len(data) < n:
        chunk = sock.recv(n - len(data))
        if not chunk:
            raise EOFError("connection closed")
        data += chunk
    return data


def read_packet(sock):
    (length,) = struct.unpack("<i", read_exact(sock, 4))
    payload = read_exact(sock, length)
    pid, ptype = struct.unpack("<ii", payload[:8])
    return pid, ptype, payload[8:-2].decode("utf-8", "replace")


def command(host, port, password, body, timeout=10):
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(packet(1, 3, password))
        while True:
            pid, ptype, _ = read_packet(sock)
            if pid == -1:
                raise RuntimeError("RCON authentication failed")
            if ptype == TYPE_AUTH_RESPONSE:
                break
        sock.sendall(packet(2, TYPE_EXEC, body))
        while True:
            pid, ptype, reply = read_packet(sock)
            if pid == 2 and ptype == TYPE_RESPONSE:
                return reply


def main():
    args = sys.argv[1:]
    wait = 0.0
    if args and args[0] == "--wait":
        wait = float(args[1])
        args = args[2:]
    host, port, password, body = args[0], int(args[1]), args[2], args[3]
    deadline = time.monotonic() + wait
    while True:
        try:
            reply = command(host, port, password, body)
            break
        except (OSError, EOFError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.5)
    sys.stdout.write(reply)
    if reply and not reply.endswith("\n"):
        sys.stdout.write("\n")


if __name__ == "__main__":
    main()