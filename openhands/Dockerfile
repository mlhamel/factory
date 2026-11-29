ARG BASE_IMAGE=scratch
FROM ${BASE_IMAGE}

USER root
ARG HOST_UID
ARG HOST_GID
RUN test "$HOST_UID" -gt 0 && test "$HOST_GID" -gt 0 \
    && old_uid="$(id -u openhands)" \
    && old_gid="$(id -g openhands)" \
    && if [ "$HOST_UID" != "$old_uid" ]; then \
         ! getent passwd "$HOST_UID" || exit 1; \
       fi \
    && if [ "$HOST_GID" != "$old_gid" ]; then \
         ! getent group "$HOST_GID" || exit 1; \
         groupmod -g "$HOST_GID" openhands; \
       fi \
    && if [ "$HOST_UID" != "$old_uid" ]; then usermod -u "$HOST_UID" openhands; fi \
    && usermod -g "$HOST_GID" openhands \
    && mkdir -p /home/openhands/.config /home/openhands/.cache \
    && chown "$HOST_UID:$HOST_GID" /home/openhands/.config /home/openhands/.cache \
    && find /home/openhands -xdev -uid "$old_uid" -exec chown -h "$HOST_UID" -- {} + \
    && find /home/openhands -xdev -gid "$old_gid" -exec chown -h ":$HOST_GID" -- {} +

USER ${HOST_UID}:${HOST_GID}
ENV HOME=/home/openhands

USER root
COPY acp_compact.py /opt/agent-canvas/tools/acp_compact.py
RUN grep -qxF 'import acp_compact' /opt/agent-canvas/tools/canvas_ui_tool.py \
  || printf '\nimport acp_compact\n' >> /opt/agent-canvas/tools/canvas_ui_tool.py
USER ${HOST_UID}:${HOST_GID}
