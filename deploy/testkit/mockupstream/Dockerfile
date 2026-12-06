# Copyright (C) 2026 QuantumNous
# SPDX-License-Identifier: AGPL-3.0-or-later
FROM golang:1.26.10-alpine AS build
WORKDIR /src
COPY go.mod *.go ./
RUN CGO_ENABLED=0 GOPROXY=off go build -trimpath -o /mockupstream .

FROM scratch
COPY --from=build /mockupstream /mockupstream
USER 65532:65532
ENV MOCK_LISTEN=:9000
ENTRYPOINT ["/mockupstream"]
