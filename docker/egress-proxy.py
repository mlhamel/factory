#!/usr/bin/env python3
"""egress-proxy.py — per-session CONNECT allow-list egress proxy (issue #612).

Session containers on the fence network (docker network create --internal)
have no route to the internet: dockerd drops every packet that does not
stay inside the fence. This proxy, bound by session-run.sh to the fence
network's gateway IP on the host, is the container's only outbound path.
It speaks the HTTP CONNECT protocol: an exact hostname match against the
--allow list is tunneled end-to-end (TLS untouched); every other request
is answered 403 before any upstream connection is attempted and logged to
stderr as DENY. Clients that ignore the proxy env are stopped at the
network layer by the same --internal drop.

  python3 docker/egress-proxy.py --bind 172.18.0.1 \
      --port-file /tmp/... --allow github.com --allow api.github.com
"""
import argparse
import select
import socket
import socketserver
import sys

READ_TIMEOUT = 10
UPSTREAM_TIMEOUT = 30
HEADER_LIMIT = 8192
BUFFER_SIZE = 65536

CONNECT_OK = b"HTTP/1.1 200 Connection established\r\n\r\n"
CONNECT_DEAD = b"HTTP/1.1 502 Bad Gateway\r\nConnection: close\r\n\r\n"
DENIED = b"HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n"


def log(msg):
    print(msg, file=sys.stderr, flush=True)


def splice(client, upstream):
    """Shuffle bytes until either tunnel side closes, then close both."""
    sockets = [client, upstream]
    try:
        while True:
            ready, _, errs = select.select(sockets, [], sockets)
            if errs:
                return
            for s in ready:
                data = s.recv(BUFFER_SIZE)
                if not data:
                    return
                (upstream if s is client else client).sendall(data)
    except OSError:
        pass
    finally:
        client.close()
        upstream.close()


class GateServer(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True


class GateHandler(socketserver.BaseRequestHandler):
    """One inbound client connection: gate the CONNECT, then splice."""

    def handle(self):
        request = self.request
        request.settimeout(READ_TIMEOUT)
        head = self._read_head()
        request.settimeout(None)
        if head is None:
            return
        self._dispatch(head)

    def _read_head(self):
        head = b""
        while b"\r\n\r\n" not in head:
            if len(head) > HEADER_LIMIT:
                return None
            try:
                chunk = self.request.recv(4096)
            except (socket.timeout, ConnectionError):
                return None
            if not chunk:
                return None
            head += chunk
        return head

    def _dispatch(self, head):
        line = head.split(b"\r\n", 1)[0].decode("latin-1")
        parts = line.split()
        if parts and parts[0].upper() != "CONNECT":
            self._reply(DENIED)
            log("DENY non-CONNECT %r" % " ".join(parts[:1]))
            return
        # CONNECT authority: host:port — exact hostname match, any port.
        if len(parts) != 3 or ":" not in parts[1]:
            return
        host, _, port_txt = parts[1].rpartition(":")
        host = host.strip("[]").lower()
        try:
            port = int(port_txt)
        except ValueError:
            return
        if host not in self.server.allow_hosts:
            self._reply(DENIED)
            log("DENY %s:%d" % (host, port))
            return
        try:
            upstream = socket.create_connection((host, port), timeout=UPSTREAM_TIMEOUT)
        except OSError as exc:
            self._reply(CONNECT_DEAD)
            log("REFUSED %s:%d (%s)" % (host, port, exc))
            return
        log("ALLOW %s:%d" % (host, port))
        try:
            self.request.sendall(CONNECT_OK)
            splice(self.request, upstream)
        except OSError:
            pass
        finally:
            upstream.close()
            self.request.close()

    def _reply(self, payload):
        try:
            self.request.sendall(payload)
        except OSError:
            pass


def main():
    parser = argparse.ArgumentParser(
        description="Per-session egress fence: CONNECT allow-list proxy."
    )
    parser.add_argument(
        "--bind", required=True, help="IP to listen on (fence network gateway)"
    )
    parser.add_argument(
        "--port-file", required=True, help="file to write the listening port into"
    )
    parser.add_argument(
        "--allow",
        required=True,
        nargs="+",
        action="extend",
        metavar="HOST",
        help="allowed CONNECT hosts (exact names, repeated or whitespace-listed)",
    )
    args = parser.parse_args()

    server = GateServer((args.bind, 0), GateHandler)
    server.allow_hosts = frozenset(h.strip().lower() for h in args.allow if h.strip())
    with open(args.port_file, "w") as fh:
        fh.write(str(server.socket.getsockname()[1]))
    log("BOUND %s:%d allow %s" % (
        args.bind,
        server.socket.getsockname()[1],
        ",".join(sorted(server.allow_hosts)),
    ))
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
