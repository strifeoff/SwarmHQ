FROM scratch
COPY --chmod=0555 agentum-gateway /gateway
USER 65532:65532
WORKDIR /state
ENTRYPOINT ["/gateway", "-state", "/state"]
