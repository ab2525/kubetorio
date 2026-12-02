#!/usr/bin/env python3
"""Minimal Source RCON client used by the S10 throwaway harness."""

import socket
import struct
import sys
import time


class RCON:
    def __init__(self, host, port, password):
        self.sock = socket.create_connection((host, port), timeout=10)
        self.id = 0
        self._send(3, password)
        deadline = time.time() + 10
        while time.time() < deadline:
            packet = self._recv()
            if packet is None:
                raise RuntimeError("RCON auth: connection closed")
            pid, ptype, _ = packet
            if ptype == 2:
                if pid == -1:
                    raise RuntimeError("RCON auth failed")
                return
        raise RuntimeError("RCON auth timeout")

    def _send(self, ptype, body):
        self.id += 1
        data = struct.pack("<ii", self.id, ptype) + body.encode() + b"\x00\x00"
        self.sock.sendall(struct.pack("<i", len(data)) + data)
        return self.id

    def _recv(self):
        header = self._readn(4)
        if header is None:
            return None
        length = struct.unpack("<i", header)[0]
        data = self._readn(length)
        if data is None:
            return None
        pid, ptype = struct.unpack("<ii", data[:8])
        return pid, ptype, data[8:-2].decode(errors="replace")

    def _readn(self, n):
        buf = b""
        while len(buf) < n:
            chunk = self.sock.recv(n - len(buf))
            if not chunk:
                return None
            buf += chunk
        return buf

    def cmd(self, command):
        cid = self._send(2, command)
        deadline = time.time() + 60
        while time.time() < deadline:
            packet = self._recv()
            if packet is None:
                break
            pid, ptype, body = packet
            if pid == cid and ptype == 0:
                return body
        return ""


if __name__ == "__main__":
    client = RCON(sys.argv[1], int(sys.argv[2]), sys.argv[3])
    print(client.cmd(" ".join(sys.argv[4:])))