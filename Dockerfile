# Build the manager binary
FROM golang:1.26 AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Copy the Go module manifests and vendored dependencies
COPY go.mod go.mod
COPY go.sum go.sum
COPY vendor/ vendor/

# Copy the go source
COPY cmd/ cmd/
COPY api/ api/
COPY internal/ internal/
COPY Makefile Makefile

# Build
RUN make manager

FROM registry.access.redhat.com/ubi9/ubi-minimal:9.7

WORKDIR /
COPY --from=builder /workspace/manager .

RUN ["groupadd", "--system", "-g", "201", "sambanova"]
RUN ["useradd", "--system", "-u", "201", "-g", "201", "-s", "/sbin/nologin", "sambanova"]

USER 201:201

ENTRYPOINT ["/manager"]
