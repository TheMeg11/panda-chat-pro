# CI workflow (manual installation required)

Tokens without the `workflow` scope cannot push files under `.github/workflows/`.
To enable CI, create `.github/workflows/ci.yml` with the content below, either in
the GitHub web UI or with a token that has `workflow` scope.

```yaml
name: CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]

jobs:
  test:
    name: Build · Unit · End-to-end
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4

      - uses: actions/setup-node@v4
        with:
          node-version: 22
          cache: npm
          cache-dependency-path: web/package-lock.json

      - uses: actions/setup-go@v5
        with:
          go-version: "1.24"
          cache-dependency-path: server/go.sum

      - name: Install web dependencies
        run: npm ci
        working-directory: web

      # builds the SPA (tsc + vite), go vet, go test, go build, then runs the
      # HTTP-API, realtime/avatar and v2-migration suites on fresh servers
      - name: Build & test
        run: ./scripts/test-all.sh

  docker:
    name: Docker image
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Build
        run: docker build -t panda-chat:ci .
      - name: Boot & health check
        run: |
          docker run -d --name pc -p 3000:3000 -e APP_SECRET=ci-secret-0123456789abcdef panda-chat:ci
          for i in $(seq 30); do curl -fs localhost:3000/api/health && exit 0; sleep 1; done
          docker logs pc; exit 1
```
