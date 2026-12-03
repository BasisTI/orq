# Imagem do orq servidor (US #125), publicada pelo .github/workflows/imagem.yml. Só o servidor
# roda em container: daemon, CLI e TUI são da máquina de quem usa.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/BasisTI/orq/internal/cli.Version=${VERSION} -X github.com/BasisTI/orq/internal/cli.Commit=${COMMIT}" \
    -o /out/orq ./cmd/orq

# Sem shell nem pacotes: o binário é estático, o fuso vai embutido nele e a imagem base traz os
# certificados para o HTTPS com o Keycloak.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/orq /usr/local/bin/orq
USER 65532:65532
EXPOSE 8377
ENTRYPOINT ["/usr/local/bin/orq"]
# Fora do loopback o servidor exige ORQ_URL_PUBLICA em https (o TLS é do proxy na frente).
CMD ["servidor", "--escuta", "0.0.0.0:8377"]
