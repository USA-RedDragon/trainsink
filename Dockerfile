FROM scratch

COPY trainsink /trainsink
USER 65532:65532
ENTRYPOINT ["/trainsink"]
