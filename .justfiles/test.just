set working-directory := '..'

# Show available recipes for this module
[private]
@default:
    just --list --justfile {{source_file()}}

# Run tests with race detector
race:
    go test -race ./...

# Run tests with coverage
coverage:
    go test -cover ./...

# Generate HTML coverage report at ./coverage.html
coverage-html:
    go test -coverprofile=coverage.out ./...
    go tool cover -html=coverage.out -o coverage.html
    @echo "Open coverage.html in a browser to view."

# Run tests with verbose output
verbose:
    go test -v ./...

# Prove signed release discovery, missing assets, bulk update and receipt readback.
updates-container:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/updates.test ./internal/app
    docker run --rm -v "$PWD/bin/updates.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git bash >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run TestPluginProfileSignedLifecyclePreservesState"'

# Run benchmarks (single iteration; use -count=N for more)
bench:
    go test -bench=. -benchtime=1x -run=^$ ./...

# Run the no-TTY integration lane (builds the binary and drives it headless)
notty:
    go test -tags notty -run 'NoTTY' -count=1 -v ./internal/cli/

# Run starter subprocess tests inside an isolated Linux filesystem.
starter:
    docker run --rm -v "{{invocation_directory()}}:/src:ro" golang:1.26-alpine sh -c 'cp -a /src /work && cd /work && go test -tags container_fs -run "Test(ExecuteStarter|StarterResult)" ./internal/app'

# Run Go tests in a container on a copy of the source: no home is mounted and no installer code runs on the host.
go-test-container run="." pkgs="./...":
    docker run --rm -v "{{invocation_directory()}}:/src:ro" golang:1.26-alpine sh -c 'apk add --no-cache git bash zsh fish >/dev/null && cp -a /src /work && chown -R nobody /work && mkdir -p /tmp/h && chown nobody /tmp/h && su nobody -s /bin/sh -c "cd /work && HOME=/tmp/h GOCACHE=/tmp/gocache GOMODCACHE=/tmp/gomod GOFLAGS=-buildvcs=false go test -v -count=1 -run \"{{run}}\" {{pkgs}}"'

# Pass absolute paths to Linux Camp/Fest binaries for end-to-end onboarding.
starter-real camp_binary fest_binary:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/starter-integration.test ./internal/cli
    docker run --rm -v "$PWD/bin/starter-integration.test:/starter.test:ro" -v "{{camp_binary}}:/tools/camp:ro" -v "{{fest_binary}}:/tools/fest:ro" -e STARTER_CAMP_BINARY=/tools/camp -e STARTER_FEST_BINARY=/tools/fest golang:1.26-alpine sh -c 'apk add --no-cache git bash >/dev/null && su nobody -s /bin/sh -c "/starter.test -test.v -test.run TestStarterInstallAndCurrentUpdate"'

# Compile on the host and execute filesystem-mutating Windows proofs in Server Core.
windows-install-container-proof:
    pwsh -NoProfile -File scripts/ci/windows-install-container-proof.ps1

# Prove a non-Windows pwsh profile append without mutating the host filesystem.
pwsh-append-container-proof:
    docker run --rm -v "{{invocation_directory()}}:/src:ro" golang:1.26-alpine sh -c 'cp -a /src /work && cd /work && go test -tags container_fs -run "^TestPwshAppendPreservesHostPathSeparator$" -count=1 ./internal/app'

# Verify generated helpers in actual Bash, Zsh and Fish startup sessions.
shell-integration-container-proof:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/shell-integration.test ./internal/shellsetup
    docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/shell-integration.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run TestZshCompletionPolicyAndLegacyHelper\|TestAppToolDirectorySurvivesShellStartup\|TestShimBlock\|TestProbeShims"'

# Verify setup preserves custom launchers while distinguishing broken startup.
integration-reconcile-container-proof docker_context="":
    #!/usr/bin/env bash
    set -euo pipefail
    docker=(docker)
    if [ -n {{quote(docker_context)}} ]; then
        docker+=(--context {{quote(docker_context)}})
    fi
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/integration-reconcile.test ./internal/app
    "${docker[@]}" run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/integration-reconcile.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run TestIntegration\|TestUnsupportedShell"'

# Prove sudo/root cannot mutate provider hooks or remove the Obey receipt/binary.
uninstall-root-container-proof:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/uninstall-root.test ./internal/cli
    docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/uninstall-root.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git >/dev/null && /proof -test.v -test.run "^TestUninstallObeyRootPreservesReceiptBinaryAndHooks$"'
    docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/uninstall-root.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run ^TestUninstallObeyRemovesProviderShims$"'

# Prove Festival App resolution, download, journal and swap inside a Linux container.
app-container-proof:
    #!/usr/bin/env bash
    set -euo pipefail
    pkgs=(app artifacts installer cli)
    rm -rf bin/app-proof && mkdir -p bin/app-proof
    for pkg in "${pkgs[@]}"; do
      CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go test -c -tags container_fs -o "bin/app-proof/$pkg.test" "./internal/$pkg"
    done
    docker run --rm --tmpfs /tmp:rw,exec,size=1g,mode=1777 -v "$PWD/bin/app-proof:/proof:ro" golang:1.26-bookworm bash -euc '
      for t in /proof/*.test; do
        out="$(su nobody -s /bin/bash -c "$t -test.v -test.count=1 -test.run \"^TestApp[A-Z]\"" 2>&1)" || { printf "%s\n" "$out"; exit 1; }
        printf "%s\n" "$out"
        printf "%s\n" "$out" | grep -q "^--- PASS: TestApp[A-Z]" || { echo "$t ran no TestApp tests" >&2; exit 1; }
        if printf "%s\n" "$out" | grep -q -- "--- SKIP"; then echo "$t skipped a test" >&2; exit 1; fi
      done'
