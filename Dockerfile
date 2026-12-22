# 실행 단위마다 같은 Dockerfile을 쓴다: docker build --build-arg APP=api|engine|fakes .
# api 이미지는 관리 페이지 화면(web/admin 빌드 결과)을 /admin-static 에 담아 /admin/ 에서 낸다.
FROM node:24-alpine AS web
WORKDIR /web
COPY web/admin/package.json web/admin/package-lock.json ./
RUN npm ci
COPY web/admin ./
RUN npm run build

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG APP=engine
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /app ./cmd/${APP}

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /app /app
# ponytail: engine·fakes 이미지에도 화면 파일(수백 KB)이 들어간다. 커지면 APP별 최종 단계로 나눈다.
COPY --from=web /web/dist /admin-static
ENTRYPOINT ["/app"]
