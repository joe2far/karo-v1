FROM ghcr.io/block/goose:latest

# The upstream goose image runs as a non-root user, so a later `RUN chmod`
# on root-owned COPY'd files fails with "Operation not permitted". Set the
# executable bit at COPY time via BuildKit's --chmod flag instead.
COPY --chmod=0755 bootstrap.sh /usr/local/bin/karo-bootstrap
COPY --chmod=0755 generate-goose-config.sh /usr/local/bin/karo-generate-goose-config
COPY --chmod=0755 build-task-prompt.sh /usr/local/bin/karo-build-task-prompt
COPY recipes/ /etc/karo/recipes/

ENTRYPOINT ["/usr/local/bin/karo-bootstrap"]
