#!/bin/sh
# Ensure /data is writable by the app user regardless of how the volume was mounted.
# This runs as root before dropping privileges.
chown -R mmail:mmail /data
exec su-exec mmail /m-mail "$@"
