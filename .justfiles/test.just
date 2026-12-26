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

# Prove Obey Voice install, failed start, upgrade, repair and uninstall with real files.
obey-voice-container:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/obey-voice.test ./internal/app
    out="$(docker run --rm -v "$PWD/bin/obey-voice.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git bash >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run ^TestObeyVoice"' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    for want in TestObeyVoiceLifecycle TestObeyVoiceInstallRefusals TestObeyVoiceThroughHomebrew; do
        grep -q -e "--- PASS: $want" <<<"$out" || { echo "$want did not run and pass" >&2; exit 1; }
    done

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
# SHELL is bash, as on the CI runner, so shell setup and provider shims run in the same tests there and here.
go-test-container run="." pkgs="./...":
    docker run --rm -v "{{invocation_directory()}}:/src:ro" golang:1.26-alpine sh -c 'apk add --no-cache git bash zsh fish >/dev/null && cp -a /src /work && chown -R nobody /work && mkdir -p /tmp/h && chown nobody /tmp/h && su nobody -s /bin/sh -c "cd /work && SHELL=/bin/bash HOME=/tmp/h GOCACHE=/tmp/gocache GOMODCACHE=/tmp/gomod GOFLAGS=-buildvcs=false go test -v -count=1 -run \"{{run}}\" {{pkgs}}"'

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
    out="$(docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/shell-integration.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run TestZshCompletionPolicyAndLegacyHelper\|TestAppToolDirectorySurvivesShellStartup\|TestShimBlock\|TestProbeShims"' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    names=(TestZshCompletionPolicyAndLegacyHelper TestShimBlockIsPOSIX)
    for t in TestAppToolDirectorySurvivesShellStartup TestShimBlockWinsOverLaterPathLine TestShimBlockIsInteractiveOnly TestShimBlockSafeWhenDirectoryMissing TestShimBlockIdempotentAcrossNestedStarts TestShimBlockGlobCharactersInDirectory TestShimBlockApostropheDirectory TestProbeShimsResolvesWithoutRunningProviders TestProbeShimsMissingToolPrintsEmptyPath TestProbeShimsFromAForegroundTerminal; do
        for s in bash zsh fish; do names+=("$t/$s"); done
    done
    for want in "${names[@]}"; do
        grep -q -e "--- PASS: $want" <<<"$out" || { echo "$want did not run and pass" >&2; exit 1; }
    done
    if grep -q -e '--- SKIP: \(TestZsh\|TestAppTool\|TestShimBlock\|TestProbeShims\)' <<<"$out"; then echo "a proof test skipped" >&2; exit 1; fi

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
    out="$("${docker[@]}" run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/integration-reconcile.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run TestIntegration\|TestUnsupportedShell"' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    all3=(
        TestIntegrationShimsEnsureWritesHelperAndPrependsDirectory
        TestIntegrationShimsOldObeyNotOwnedKeepsFunctionHelper/exit1
        TestIntegrationShimsOldObeyNotOwnedKeepsFunctionHelper/exit0_text
        TestIntegrationShimsOldObeyOwnedAsksForUpdate
        TestIntegrationShimsEnsureFailureLeavesHelperUntouched
        TestIntegrationShimsFutureSchemaIsUnavailableEvenWhenOwned
        TestIntegrationShimsShellInitFailureHasCause
        TestIntegrationShimsProviderStatuses
        TestIntegrationShimsReorderWritesBlockAtEnd
        TestIntegrationShimsReorderMovesBlockPastLaterLines
        TestIntegrationShimsReorderedReportsOwnDefinition
        TestIntegrationShimsProviderInstallerBlock_grok
        TestIntegrationShimsGrokReinstallShadowsAgain
        TestIntegrationShimsPersonsLaterPathLineKeepsWinning
        TestIntegrationShimsLateStartupLineStaysShadowed
        TestIntegrationShimsProbeFailureIsReportedNotFatal
        TestIntegrationShimsCheckModeWritesNothing
        TestIntegrationShimsCheckHasTotalDeadline
        TestIntegrationShimsNoStateFileWithoutBlock
        TestIntegrationShimsDisableRemovesEverything
        TestIntegrationShimsDisableRestoresExactBytes/final_newline
        TestIntegrationShimsDisableRestoresExactBytes/no_final_newline
        TestIntegrationShimsDisableSweepsWithoutObey
        TestIntegrationShimsNoShellSetupInstallOptOut
        TestIntegrationShimsKeepPathOrder
        TestIntegrationShimsDeletedBlockIsNeverReAdded
        TestIntegrationShimsDeletedBlockWithoutShadowIsSilent
        TestIntegrationShimsUnreadableStateBlocksWrites
        TestIntegrationShimsMatchedPairBroken
        TestIntegrationShimsReadOnlyProfile
        TestIntegrationShimsOldObeyAfterShimsRemovesThem
        TestIntegrationShimsObeyGoneRemovesShimsAndBlock
        TestIntegrationShimsNeverTouchDaemonOrHooks
        TestIntegrationShimsLongFunction/wrapped_4k
        TestIntegrationShimsLongFunction/absolute_4k
        TestIntegrationShimsLongFunction/over_limit
        TestIntegrationShimsStateFollowsDisk
        TestIntegrationShimsLegacyPathShellStarts/old_unowned
        TestIntegrationShimsLegacyPathShellStarts/old_owned
        TestIntegrationShimsLegacyPathShellStarts/obey_absent
        TestIntegrationShimsDefinitionsThatBypassTheShim/legacy_local_alias_only
        TestIntegrationShimsDefinitionsThatBypassTheShim/alias_runs_npx
        TestIntegrationShimsOwnDefinitionCommandPosition/mention_alias
        TestIntegrationShimsOwnDefinitionCommandPosition/mention_function
        TestIntegrationShimsOwnDefinitionCommandPosition/argument
        TestIntegrationShimsOwnDefinitionCommandPosition/pipeline
        TestIntegrationShimsOwnDefinitionCommandPosition/two_lines
        TestIntegrationShimsOwnDefinitionCommandPosition/assignment
        TestIntegrationsFreshRepairAndOptOut
        TestIntegrationsPreserveCustomProviderAndReportConflict
    )
    names=(
        TestIntegrationShimsProviderInstallerBlock_codex/bash
        TestIntegrationShimsProviderInstallerBlock_codex/zsh
        TestIntegrationShimsProviderInstallerBlock_codexFish/fish
        TestIntegrationShimsCodexZprofileShape/zsh
        TestIntegrationShimsDisableUsesRecordedProfiles/bash
        TestIntegrationShimsBashDeclinesPerProfile
        TestIntegrationShimsBashLoginAndNonLogin/neither
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/bash/legacy_probe_unowned
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/zsh/legacy_probe_unowned
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/zsh/legacy_probe_owned
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/bash/shell_init
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/bash/shims_check
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/bash/bridge
        TestIntegrationShimsBudgetExpiryIsTaggedEverywhere/bash/terminal_input
        TestIntegrationShimsCancelledContextNeverRemoves/bash
        TestIntegrationShimsPhaseEndsMidProbe/bash
        TestIntegrationShimsArithmeticAboveMainBlock/bash
        TestIntegrationShimsArithmeticAboveMainBlock/zsh
        TestIntegrationShimsUncheckedStartRunsFirstNextTime/bash
        TestIntegrationShimsOldObeyHangingCheckIsTagged/bash
        TestIntegrationShimsBridgeOwnDeadlineIsTagged/bash
        TestIntegrationShimsTerminalInputOwnDeadlineIsTagged/bash
        TestIntegrationShimsReprobeTimeoutSaysWhatWasChecked/bash
        TestIntegrationShimsLongFunctionShadowedGetsBlock/bash
        TestIntegrationShimsLongFunctionShadowedGetsBlock/zsh
        TestIntegrationShimsStampStaleIsNotReady/bash
        TestIntegrationShimsUnsupportedPath/apostrophe/bash
        TestIntegrationShimsUnsupportedPath/apostrophe/zsh
        TestIntegrationShimsUnsupportedPath/apostrophe/fish
        TestIntegrationShimsUnsupportedPath/colon/bash
        TestIntegrationShimsUnsupportedPath/double_quote/bash
        TestIntegrationShimsObeyRefusalIsAFinding/bash
        TestIntegrationShimsEnsureErrorsAreFailures/eacces/bash
        TestIntegrationShimsEnsureErrorsAreFailures/enospc/bash
        TestIntegrationShimsEnsureErrorsAreFailures/read_only/bash
        TestIntegrationShimsShadowedNpxAliasIsNotReordered/zsh
        TestIntegrationShimsApplyHangingProbeIsBounded/bash
        TestIntegrationShimsSlowLoginStartGivesPartialCheck/bash
        TestIntegrationShimsBashNonLoginOnlyDefinitions/absolute_alias
        TestIntegrationShimsBashNonLoginOnlyDefinitions/own_function
        TestIntegrationShimsHeredocMarkersAreLeftAlone/bash
        TestIntegrationShimsHeredocMarkersAreLeftAlone/zsh
        TestIntegrationShimsOpenQuoteHidesMarkers/bash
        TestIntegrationShimsOpenQuoteHidesMarkers/zsh
        TestIntegrationShimsBashLoginAndNonLogin/login_only
        TestIntegrationShimsBashLoginAndNonLogin/non_login_only
        TestIntegrationShimsBashLoginAndNonLogin/both
        TestIntegrationShimsBashLoginAndNonLogin/bash_profile_does_not_source_bashrc
        TestIntegrationShimsBashLoginAndNonLogin/dot_profile_only
        TestIntegrationShimsReportJSONShape/bash
        TestIntegrationsCustomProviderDoesNotHideBrokenStartup
    )
    for t in "${all3[@]}"; do
        for s in bash zsh fish; do
            case "$t" in */*) names+=("${t%%/*}/$s/${t#*/}") ;; *) names+=("$t/$s") ;; esac
        done
    done
    for want in "${names[@]}"; do
        grep -q -e "--- PASS: $want" <<<"$out" || { echo "$want did not run and pass" >&2; exit 1; }
    done
    if grep -q -e '--- SKIP: TestIntegrationShims' <<<"$out"; then echo "a proof test skipped" >&2; exit 1; fi

# Run the integration repair against a real Linux obey binary (build it from the obey tree that has `wrap shims`).
integration-real-obey-container-proof obey_binary:
    #!/usr/bin/env bash
    set -euo pipefail
    test -x {{quote(obey_binary)}}
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/integration-real-obey.test ./internal/app
    out="$(docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/integration-real-obey.test:/proof:ro" -v {{quote(obey_binary)}}:/tools/obey:ro -e FESTIVAL_PROOF_OBEY=/tools/obey alpine:3.21 sh -c 'apk add --no-cache bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run ^TestIntegrationRealObey"' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    for s in bash zsh fish; do grep -q -e "--- PASS: TestIntegrationRealObeyEnsuresAndRemovesShims/$s" <<<"$out" || { echo "real obey proof did not run for $s" >&2; exit 1; }; done
    if grep -q -e '--- SKIP: TestIntegrationRealObey' <<<"$out"; then echo "the real obey proof skipped" >&2; exit 1; fi

# Run the shell and reconcile proofs with bash 3.2.57, the shell macOS ships.
bash32-container-proof:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    docker build -q -t festival-installer-bash32:local -f scripts/ci/bash32.Dockerfile scripts/ci >/dev/null
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/bash32-shell.test ./internal/shellsetup
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/bash32-app.test ./internal/app
    out="$(docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -e FESTIVAL_EXPECT_BASH=3.2.57 -v "$PWD/bin/bash32-shell.test:/shell.test:ro" -v "$PWD/bin/bash32-app.test:/app.test:ro" festival-installer-bash32:local sh -c 'useradd -m probe 2>/dev/null || true; su probe -s /bin/sh -c "PATH=/opt/bash32/bin:/usr/bin:/bin /shell.test -test.v -test.run \"TestBashVersionIs32|TestShimBlock|TestProbeShims\" && PATH=/opt/bash32/bin:/usr/bin:/bin /app.test -test.v -test.run \"TestBashVersionIs32|TestIntegrationShims.*/bash\""' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    for want in TestBashVersionIs32 TestShimBlockWinsOverLaterPathLine/bash TestShimBlockIsInteractiveOnly/bash TestProbeShimsResolvesWithoutRunningProviders/bash TestProbeShimsFromAForegroundTerminal/bash TestIntegrationShimsProviderStatuses/bash TestIntegrationShimsReorderWritesBlockAtEnd/bash TestIntegrationShimsReorderMovesBlockPastLaterLines/bash TestIntegrationShimsDisableRemovesEverything/bash TestIntegrationShimsKeepPathOrder/bash TestIntegrationShimsOwnDefinitionCommandPosition/bash/mention_function TestIntegrationShimsOwnDefinitionCommandPosition/bash/two_lines; do
        grep -q -e "--- PASS: $want" <<<"$out" || { echo "$want did not run and pass" >&2; exit 1; }
    done
    if grep -q -e '--- SKIP: \(TestBashVersionIs32\|TestShimBlock\|TestProbeShims\|TestIntegrationShims\)' <<<"$out"; then echo "a bash 3.2 proof skipped" >&2; exit 1; fi

# Prove sudo/root cannot mutate provider hooks or remove the Obey receipt/binary, and that uninstall removes provider shims.
uninstall-root-container-proof:
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p bin
    CGO_ENABLED=0 GOOS=linux GOARCH=$(go env GOARCH) go test -c -tags container_fs -o bin/uninstall-root.test ./internal/cli
    root="$(docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/uninstall-root.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git >/dev/null && /proof -test.v -test.run "^TestUninstallObeyRootPreservesReceiptBinaryAndHooks$"' 2>&1)" || { printf '%s\n' "$root"; exit 1; }
    printf '%s\n' "$root"
    grep -q -e '--- PASS: TestUninstallObeyRootPreservesReceiptBinaryAndHooks' <<<"$root" || { echo "TestUninstallObeyRootPreservesReceiptBinaryAndHooks did not run and pass" >&2; exit 1; }
    user="$(docker run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/uninstall-root.test:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache git bash zsh fish >/dev/null && su nobody -s /bin/sh -c "/proof -test.v -test.run \"^(TestUninstallObeyRemovesProviderShims|TestUpdateObeyRefreshesShimStamp)$\""' 2>&1)" || { printf '%s\n' "$user"; exit 1; }
    printf '%s\n' "$user"
    for want in TestUninstallObeyRemovesProviderShims/obey_removed TestUninstallObeyRemovesProviderShims/another_obey_remains_on_PATH TestUninstallObeyRemovesProviderShims/that_obey_cannot_write_shims TestUninstallObeyRemovesProviderShims TestUpdateObeyRefreshesShimStamp; do
        grep -q -e "--- PASS: $want" <<<"$user" || { echo "$want did not run and pass" >&2; exit 1; }
    done
    if grep -q -e '--- SKIP: TestUninstallObeyRemovesProviderShims' <<<"$user"; then echo "a proof test skipped" >&2; exit 1; fi

# Prove the wrap notice code in containers: its pure tests, and the real ack command through the command tree.
wrap-notice-container-proof docker_context="":
    #!/usr/bin/env bash
    set -euo pipefail
    docker=(docker)
    if [ -n {{quote(docker_context)}} ]; then
        docker+=(--context {{quote(docker_context)}})
    fi
    rm -rf bin/wrap-notice
    mkdir -p bin/wrap-notice
    for pkg in app cli tui; do
      CGO_ENABLED=0 GOOS=linux GOARCH="$(go env GOARCH)" go test -c -tags container_fs -o "bin/wrap-notice/$pkg.test" "./internal/$pkg"
    done
    out="$("${docker[@]}" run --rm --tmpfs /tmp:rw,exec,size=256m,mode=1777 -v "$PWD/bin/wrap-notice:/proof:ro" alpine:3.21 sh -c 'apk add --no-cache bash zsh fish git >/dev/null && for t in app cli tui; do echo "== $t"; su nobody -s /bin/sh -c "cd /tmp && /proof/$t.test -test.v -test.count=1 -test.run ^TestWrapNotice" || exit 1; done' 2>&1)" || { printf '%s\n' "$out"; exit 1; }
    printf '%s\n' "$out"
    # go test exits 0 when the filter matches nothing, and a skipped test proves nothing.
    if printf '%s\n' "$out" | grep -q -e '--- SKIP'; then echo "wrap-notice proof: a test was skipped" >&2; exit 1; fi
    for t in app cli tui; do
      if ! printf '%s\n' "$out" | awk -v t="== $t" '$0==t{on=1;next} /^== /{on=0} on&&/^--- PASS: TestWrapNotice/{n++} END{exit n==0}'; then
        echo "wrap-notice proof: no TestWrapNotice test passed in $t" >&2; exit 1
      fi
    done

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
