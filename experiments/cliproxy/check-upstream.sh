#!/bin/sh
# Run in the pinned dependency so upstream tests can import internal packages.
set -eu
cd "$(dirname "$0")"
module=github.com/router-for-me/CLIProxyAPI/v8
go mod download "$module"
source_dir=$(go list -m -f '{{.Dir}}' "$module")
test -n "$source_dir"
cd "$source_dir"

join_patterns() {
  (IFS='|'; printf '%s' "$*")
}

# Run both groups even if one fails. Preserve a nonzero exit for any failure.
status=0
go test -mod=readonly -p 5 -count=1 -timeout=150s -v \
  ./sdk/api/handlers/claude \
  ./sdk/api/handlers/openai \
  ./internal/runtime/executor \
  ./sdk/cliproxy/executor \
  ./sdk/cliproxy/auth \
  ./sdk/cliproxy \
  ./internal/registry \
  ./sdk/api/handlers \
  -run "^Test($(join_patterns \
    'ClaudeCooldown' \
    'Claude56' \
    'ClaudeExecutor_(CloakedOpus56|PreservedThinking)' \
    'Claude(Discovery|UnknownModel|OnDemandRead|StalledRead|ModelThinkingSupport)' \
    'ClaudeLastCredential429' \
    'WriteClaudeErrorResponse_IncludesRetryAfter' \
    '.*Interrupt' \
    'CodexAutoExecutorRequiredUpstreamWebsocketRejectsHTTPFallback' \
    'UpstreamWebsocketReplayRequiredError' \
    'AfterAuthCredentialTerminate' \
    'AfterAuthTerminateScope' \
    'HandlerAfterAuthCredentialTerminate' \
    '.*ExecutorWrapper' \
    'EmbeddedCodexClientModels' \
    'CodexClientModelsResponseClientVersionFiltering'))" || status=1

go test -mod=readonly -p 5 -count=1 -timeout=150s -v \
  ./sdk/api/handlers/openai \
  ./internal/runtime/executor \
  ./sdk/cliproxy/auth \
  ./sdk/cliproxy \
  ./sdk/api/handlers \
  ./internal/api/handlers/management \
  ./internal/api/middleware \
  ./internal/runtime/executor/helps \
  -run "^Test($(join_patterns \
    'ExecuteProtocolWithAuthManagerUsesForcedProvider' \
    'ExecuteModel(Stream)?PropagatesForcedProviderAndAuthID' \
    'Issue7568ClaudeThreadSurvives' \
    'ManagerPluginSchedulerAcrossPriorities' \
    'PayloadBarrier(CodexImageFilter|ClaudeDoesNotReplayFiltersOrReinjectIdentity|EffectiveServiceTierUsageAfterOverride)' \
    'ResponsesWebsocket(DuplexTurnAuthLeavesContextIdentity|ClosesForHTTPReplayWhenWebsocketEligibilityChanges|PrewarmHandledLocallyForSSEUpstream|MergesTranscriptForNonPassthroughUpstream)' \
    'WriteWebsocketCloseForUpstreamErrorMirrorsMessageTooBig' \
    'RequestLoggingMiddlewareErrorLogKeepsUpstreamResponseWhenRequestLogDisabled' \
    'RecordAPIRequestClonesDeferredBodyWhenRequestLogDisabled' \
    'GetAuthStatusRejectsUnknownStateAndAcceptsCompletedState' \
    'EnrichAuthSelectionError_IncludesUpstreamErrorFromCause'))" || status=1
exit "$status"
