FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/guardrail-mock .

FROM scratch
COPY --from=build /out/guardrail-mock /guardrail-mock
EXPOSE 8834
ENTRYPOINT ["/guardrail-mock"]
