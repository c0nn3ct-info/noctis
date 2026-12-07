#!/usr/bin/env python3
"""Synthetic HTTP origin for the bench: /  answers a fixed line, /stream sends one
byte every half second for two minutes (a connection that stays open), and /whoami
echoes the client address the origin saw (the proxy's, never the Mac's)."""
import socket, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_GET(self):
        if self.path.startswith("/stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/plain")
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            try:
                for _ in range(240):
                    self.wfile.write(b"1\r\nx\r\n"); self.wfile.flush(); time.sleep(0.5)
                self.wfile.write(b"0\r\n\r\n")
            except OSError:
                pass
            return
        body = b"noctis-origin-ok\n" if not self.path.startswith("/whoami") else (self.client_address[0] + "\n").encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Connection", "close")
        self.end_headers()
        self.wfile.write(body)

class S(ThreadingHTTPServer):
    address_family = socket.AF_INET6
    daemon_threads = True
    def server_bind(self):
        self.socket.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
        super().server_bind()

S(("::", 8080), H).serve_forever()
