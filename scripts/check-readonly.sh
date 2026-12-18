#!/usr/bin/env bash
# Fails if our code could send anything to WhatsApp. Run in CI and by `make check`.
#
# 1. Only internal/wa (and the throwaway cmd/spike) may import whatsmeow.
# 2. Those packages may not call any send, presence, read-receipt, revoke, media-retry,
#    group, profile or privacy method, nor turn on automatic re-requests to the phone.
#
# whatsmeow itself still sends protocol messages to the owner's own phone (app-state key
# requests, needed for contact names). Those never reach other people; see PLAN.md.
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0
allowed='^\./(internal/wa|cmd/spike)/'

importers=$(grep -rl --include='*.go' 'go.mau.fi/whatsmeow' . | grep -Ev "$allowed" || true)
if [[ -n "$importers" ]]; then
  echo "check-readonly: only internal/wa may import whatsmeow; found in:"; echo "$importers"; fail=1
fi

forbidden='\.(Send[A-Za-z]*|MarkRead|Revoke[A-Za-z]*|BuildRevoke|BuildEdit|BuildReaction|BuildPollVote|Set[A-Z][A-Za-z]*|UpdateGroup[A-Za-z]*|UpdateBlocklist|CreateGroup|LeaveGroup|JoinGroup[A-Za-z]*|RejectCall|SubscribePresence|DangerousInternals|SendMediaRetryReceipt)\('
hits=$(grep -rnE --include='*.go' "$forbidden" internal/wa cmd/spike | grep -v '^\s*//' | grep -vE 'store\.SetOSInfo\(|\.Set(Owner|GroupMembers)\(' || true)
if [[ -n "$hits" ]]; then
  echo "check-readonly: forbidden whatsmeow call(s):"; echo "$hits"; fail=1
fi

rereq=$(grep -rnE --include='*.go' 'AutomaticMessageRerequestFromPhone\s*=\s*true' . || true)
if [[ -n "$rereq" ]]; then
  echo "check-readonly: automatic re-requests to the phone must stay off:"; echo "$rereq"; fail=1
fi

[[ $fail == 0 ]] && echo "check-readonly: ok"
exit $fail
