# shellcheck shell=bash
# shellcheck disable=SC2329  # case functions are invoked indirectly via run_case
# shellcheck disable=SC2034

# --- docker/egress fence (#612): per-session --internal net + allow-list
# proxy. The docker network probes go through stub_docker (create/inspect/rm
# branches above) so the REAL egress-proxy.py runs, bound to the stub's
# 127.0.0.2 gateway; the proxy's own CONNECT gating has direct cases below.

case_docker_session_run_fence_dryrun_args() {
  require_python3 || return 0
  new_case
  local repo rc proxy_env digits port
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dry.out" 2> "${CASE_HOME}/dry.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run exits 0"
  check_contains "${STUB_LOG}" \
    "docker network create --internal factory-fence-612-" \
    "dry-run provisions the fence network for real"
  check_contains "${CASE_HOME}/dry.err" \
    "queue-docker: fence factory-fence-612-" \
    "the fence bootstrap is echoed"
  check_contains "${CASE_HOME}/dry.err" \
    "allow=api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai" \
    "the fence echo renders the full EGRESS_ALLOW_HOSTS list"
  check_contains "${CASE_HOME}/dry.out" \
    "--network factory-fence-612-" \
    "the docker run joins the fenced network"
  check_contains "${CASE_HOME}/dry.out" \
    "--add-host host.docker.internal:127.0.0.2" \
    "the fence gateway is pinned as host.docker.internal"
  proxy_env="$(grep -o 'HTTPS_PROXY=http://host.docker.internal:[0-9]*' "${CASE_HOME}/dry.out" | head -n 1)"
  digits="${proxy_env#HTTPS_PROXY=http://host.docker.internal:}"
  case "${digits}" in
    ''|*[!0-9]*)
      echo "  FAIL: HTTPS_PROXY points at the fence proxy port (got '${proxy_env:-none}')" >&2
      CASE_FAILED=1 ;;
    *) : ;;
  esac
  port="$(grep -o 'proxy=:[0-9]*' "${CASE_HOME}/dry.err" | head -n 1 | cut -d: -f2)"
  if [ -n "${port}" ] && [ "${digits}" = "${port}" ]; then
    : > "${CASE_HOME}/proxy.port-matches"
  else
    echo "  FAIL: printed proxy port agrees with the fence echo (env '${digits}', echo '${port:-none}')" >&2
    CASE_FAILED=1
  fi
  check_contains "${CASE_HOME}/dry.out" \
    'NO_PROXY=host.docker.internal\,localhost\,127.0.0.1' \
    "the gateway and loopback are exempt from the proxy"
  check_not_contains "${STUB_LOG}" "docker run " \
    "dry-run still prints args instead of running"
  check_contains "${STUB_LOG}" "network rm factory-fence-612-" \
    "the EXIT trap tears down the fence network"
  ls -A "${CASE_HOME}/xdgrt" > "${CASE_HOME}/xdgrt.listing" 2>/dev/null
  check_empty "${CASE_HOME}/xdgrt.listing" \
    "the EXIT trap cleared the fence port file too"
  finish_case
}

case_docker_session_run_fence_create_fails() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  STUB_DOCKER_NET_CREATE_RC=1 bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/fail.out" 2> "${CASE_HOME}/fail.err" || rc=$?
  check_rc_nonzero "${rc}" "a failed fence create aborts the session"
  check_contains "${CASE_HOME}/fail.err" \
    "queue-docker: fence network create failed; aborting" \
    "the abort names the fence failure"
  check_not_contains "${STUB_LOG}" "docker run " \
    "fail-closed: no container is launched without the fence"
  finish_case
}

case_docker_session_run_fence_proxy_dead() {
  require_python3 || return 0
  new_case
  local repo rc
  # python3 present but the bind IP is not — the proxy dies before writing
  # the port file and the session aborts instead of running unfenced.
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  STUB_DOCKER_FENCE_GW="999.999.999.999" bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/dead.out" 2> "${CASE_HOME}/dead.err" || rc=$?
  check_rc_nonzero "${rc}" "a proxy that cannot bind aborts the session"
  check_contains "${CASE_HOME}/dead.err" \
    "queue-docker: fence proxy failed to start; aborting (fail-closed)" \
    "the abort names the dead proxy"
  check_not_contains "${STUB_LOG}" "docker run " \
    "fail-closed: no container is launched without the proxy alive"
  check_contains "${STUB_LOG}" "network rm factory-fence-612-" \
    "the EXIT trap tears down the half-built fence"
  finish_case
}

case_docker_session_run_fence_pidfile() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  rc=0
  bash -x "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/pid.out" 2> "${CASE_HOME}/pid.err" || rc=$?
  check_rc 0 "${rc}" "fence dry-run exits 0"
  grep -Eq "printf '%s\\\\n' [0-9]+( > .*issue-612-[0-9]+\.fence\.pid)?$" \
    "${CASE_HOME}/pid.err" || {
    echo "  FAIL: no trace of writing the fence proxy pidfile" >&2
    CASE_FAILED=1
  }
  grep -Eq "rm -f .*issue-612-[0-9]+\.fence\.pid$" \
    "${CASE_HOME}/pid.err" || {
    echo "  FAIL: no trace of the EXIT trap clearing the fence pidfile" >&2
    CASE_FAILED=1
  }
  ls "${CASE_HOME}/logs"/issue-612-*.fence.pid \
    > "${CASE_HOME}/pid.left" 2>/dev/null
  check_empty "${CASE_HOME}/pid.left" \
    "no fence pidfile survives the session"
  finish_case
}

case_docker_session_run_bridge_override_unfenced() {
  require_python3 || return 0
  new_case
  local repo rc
  stub_docker
  repo="${CASE_HOME}/repo"
  session_run_fix_repo "${repo}"
  session_run_env "${repo}"
  export QUEUE_DOCKER_NETWORK=bridge
  rc=0
  bash "${ROOT}/docker/session-run.sh" 612 --prompt "hello" --dry-run \
    > "${CASE_HOME}/bridge.out" 2> "${CASE_HOME}/bridge.err" || rc=$?
  check_rc 0 "${rc}" "the explicit bridge override exits 0"
  check_contains "${CASE_HOME}/bridge.err" \
    "network=bridge override: session container is UNFENCED" \
    "the unfenced override is loudly warned about"
  check_contains "${CASE_HOME}/bridge.out" "--network bridge" \
    "the explicit mode is honored"
  check_contains "${CASE_HOME}/bridge.out" \
    "--add-host host.docker.internal:host-gateway" \
    "the host-gateway pin survives in bridge mode"
  check_not_contains "${STUB_LOG}" "network create" \
    "no fence network is provisioned in override mode"
  check_not_contains "${CASE_HOME}/bridge.out" "HTTPS_PROXY" \
    "no proxy env is injected in bridge override mode"
  finish_case
}

case_docker_egress_proxy_deny_default() {
  require_python3 || return 0
  new_case
  local pid port
  python3 "${ROOT}/docker/egress-proxy.py" \
    --bind 127.0.0.1 --port-file "${CASE_HOME}/port" \
    --allow github.com > "${CASE_HOME}/proxy.err" 2>&1 &
  pid=$!
  port=""
  for _ in $(seq 1 50); do
    if [ -s "${CASE_HOME}/port" ]; then
      port="$(cat "${CASE_HOME}/port")"
      break
    fi
    if ! kill -0 "${pid}" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  [ -n "${port}" ] || {
    echo "  FAIL: egress proxy never published a port within 10s" >&2
    sed 's/^/    /' "${CASE_HOME}/proxy.err" >&2
    CASE_FAILED=1
  }
  python3 - "${port}" > "${CASE_HOME}/deny.out" <<'PROBE_EOF'
import socket, sys
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])), timeout=10)
s.sendall(b"CONNECT example.com:443 HTTP/1.1\r\nHost: example.com\r\n\r\n")
resp = s.recv(4096)
print(resp.split(b"\r\n")[0].decode())
print("closed" if not s.recv(4096) else "open")
s.close()
PROBE_EOF
  check_contains "${CASE_HOME}/deny.out" "403 Forbidden" \
    "an unlisted host is answered 403, never tunneled"
  check_contains "${CASE_HOME}/deny.out" "closed" \
    "the gate closes the connection after the 403"
  check_contains "${CASE_HOME}/proxy.err" "DENY example.com:443" \
    "the denial is logged to the proxy stderr"
  kill "${pid}" 2>/dev/null || true
  wait "${pid}" 2>/dev/null || true
  finish_case
}

case_docker_egress_proxy_allow_tunnel() {
  require_python3 || return 0
  new_case
  local pid hpid http_port port
  http_port="$(free_port)"
  python3 -m http.server "${http_port}" --bind 127.0.0.1 \
    > "${CASE_HOME}/http.err" 2>&1 &
  hpid=$!
  python3 "${ROOT}/docker/egress-proxy.py" \
    --bind 127.0.0.1 --port-file "${CASE_HOME}/port" \
    --allow 127.0.0.1 > "${CASE_HOME}/proxy.err" 2>&1 &
  pid=$!
  port=""
  for _ in $(seq 1 50); do
    if [ -s "${CASE_HOME}/port" ]; then
      port="$(cat "${CASE_HOME}/port")"
      break
    fi
    if ! kill -0 "${pid}" 2>/dev/null; then
      break
    fi
    sleep 0.2
  done
  [ -n "${port}" ] || {
    echo "  FAIL: egress proxy never published a port within 10s" >&2
    sed 's/^/    /' "${CASE_HOME}/proxy.err" >&2
    CASE_FAILED=1
  }
  python3 - "${port}" "${http_port}" > "${CASE_HOME}/allow.out" <<'PROBE_EOF'
import socket, sys
proxy_port, target_port = int(sys.argv[1]), int(sys.argv[2])
s = socket.create_connection(("127.0.0.1", proxy_port), timeout=10)
s.sendall(b"CONNECT 127.0.0.1:%d HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n" % target_port)
head = b""
while b"\r\n\r\n" not in head:
    head += s.recv(4096)
print(head.split(b"\r\n")[0].decode())
s.sendall(b"GET / HTTP/1.0\r\n\r\n")
body = b""
while True:
    chunk = s.recv(4096)
    if not chunk:
        break
    body += chunk
print("listing" if b"Directory listing for /" in body else "no-listing")
s.close()
PROBE_EOF
  check_contains "${CASE_HOME}/allow.out" "200 Connection established" \
    "a listed host gets the CONNECT tunnel established"
  check_contains "${CASE_HOME}/allow.out" "listing" \
    "the tunnel actually carries the HTTP round-trip"
  check_contains "${CASE_HOME}/proxy.err" \
    "ALLOW 127.0.0.1:${http_port}" \
    "the allowed tunnel is logged"
  kill "${pid}" "${hpid}" 2>/dev/null || true
  wait "${pid}" "${hpid}" 2>/dev/null || true
  finish_case
}
