#!/usr/bin/env bash
# Creates a model connection, a project and its API key through the Ragmux
# management API, and prints one line on stdout:
#
#   RAGMUX_API_KEY=sk-proj-...
#
# Everything else goes to stderr, so `../bootstrap.sh >> .env` records the key.
# Needs curl and jq. Settings come from the environment and, for the ones not
# set there, from ./.env (or $ENV_FILE); they are listed in README.md next to
# this file. The first administrator must already exist: the gateway creates it
# at its first start from ADMIN_USER and ADMIN_PASSWORD.
set -euo pipefail

log() { printf 'bootstrap: %s\n' "$*" >&2; }
die() {
    log "error: $*"
    exit 1
}

command -v curl >/dev/null || die "curl is required"
command -v jq >/dev/null || die "jq is required"

# The file is read line by line and never sourced: nothing in it is executed.
env_file="${ENV_FILE:-.env}"
load_setting() {
    local key=$1 value
    [ -z "${!key:-}" ] || return 0
    [ -f "$env_file" ] || return 0
    value="$(sed -n "s/^${key}=//p" "$env_file" | tail -n 1 | tr -d '\r')"
    case "$value" in
    \"*\") value="${value#\"}" value="${value%\"}" ;;
    \'*\') value="${value#\'}" value="${value%\'}" ;;
    esac
    printf -v "$key" '%s' "$value"
}
for key in RAGMUX_URL ADMIN_USER ADMIN_PASSWORD PROJECT_NAME \
    PROVIDER_TYPE PROVIDER_API_KEY PROVIDER_BASE_URL MODEL_NAME \
    EMBEDDING_PROVIDER_TYPE EMBEDDING_API_KEY EMBEDDING_BASE_URL EMBEDDING_MODEL_NAME; do
    load_setting "$key"
done

RAGMUX_URL="${RAGMUX_URL:-http://localhost:8765}"
ADMIN_USER="${ADMIN_USER:-admin}"
PROJECT_NAME="${PROJECT_NAME:-example}"
PROVIDER_TYPE="${PROVIDER_TYPE:-openai}"
[ -n "${ADMIN_PASSWORD:-}" ] || die "ADMIN_PASSWORD is not set (see .env.example)"
[ -n "${MODEL_NAME:-}" ] || die "MODEL_NAME is not set (a chat model your provider serves)"
base="${RAGMUX_URL%/}"

umask 077
work="$(mktemp -d "${TMPDIR:-/tmp}/ragmux-bootstrap.XXXXXX")"
trap 'rm -rf "$work"' EXIT
# Headers travel in a file and bodies on stdin, so neither the password, the
# session token nor a provider key shows up in the process list.
printf 'Content-Type: application/json\n' >"$work/headers"

# request METHOD PATH: prints the response body of a 2xx answer, and stops the
# script otherwise. A POST reads its JSON body from stdin.
request() {
    local method=$1 path=$2 status message
    local args=(-sS --max-time 60 -o "$work/body" -w '%{http_code}' -X "$method" -H "@$work/headers")
    if [ "$method" = POST ]; then
        args+=(--data-binary @-)
    fi
    status="$(curl "${args[@]}" "$base$path")" || die "cannot reach Ragmux at $base"
    case "$status" in
    2??) cat "$work/body" ;;
    *)
        message="$(jq -r '.error.message? // empty' "$work/body" 2>/dev/null || true)"
        die "$method $path failed (HTTP $status)${message:+: $message}"
        ;;
    esac
}

# Bash does not carry `set -e` into $(...), and the functions below run inside
# one: every step of theirs that can fail says so itself.

# id_of PATH NAME: the id of the item of that name in a list, or nothing.
id_of() {
    local list
    list="$(request GET "$1")" || return 1
    jq -r --arg name "$2" 'first((. // [])[] | select(.name == $name) | .id) // empty' <<<"$list" ||
        die "GET $1 did not answer with a list: is $base the Ragmux management API?"
}

# ensure_connection NAME TYPE MODEL BASE_URL API_KEY: prints the connection id.
# A connection left by an earlier run is reused as it is.
ensure_connection() {
    local id response
    id="$(id_of /admin/api/models "$1")" || return 1
    if [ -n "$id" ]; then
        log "reusing the model connection \"$1\" (its stored settings are kept)"
    else
        response="$(NAME=$1 TYPE=$2 MODEL=$3 URL=$4 KEY=$5 jq -n \
            '{name: env.NAME, provider_type: env.TYPE, model_name: env.MODEL, base_url: env.URL, api_key: env.KEY}' |
            request POST /admin/api/models)" || return 1
        id="$(jq -er .id <<<"$response")" || die "the gateway returned no id for the model connection \"$1\""
        log "created the model connection \"$1\""
    fi
    printf '%s\n' "$id"
}

export ADMIN_USER ADMIN_PASSWORD
login="$(jq -n '{username: env.ADMIN_USER, password: env.ADMIN_PASSWORD, bearer: true}' |
    request POST /admin/api/login)"
token="$(jq -r '.token // empty' <<<"$login")" || die "$base did not answer like the Ragmux management API"
[ -n "$token" ] || die "the login returned no token; use an account without two-factor login"
printf 'Authorization: Bearer %s\n' "$token" >>"$work/headers"

# Checked first, so that a second run changes nothing.
existing="$(id_of /admin/api/projects "$PROJECT_NAME")" || exit 1
[ -z "$existing" ] || die "the project \"$PROJECT_NAME\" already exists and its key was shown only once: set PROJECT_NAME to another name, or rotate the key in the dashboard"

connection_id="$(ensure_connection "$PROJECT_NAME-chat" "$PROVIDER_TYPE" "$MODEL_NAME" \
    "${PROVIDER_BASE_URL:-}" "${PROVIDER_API_KEY:-}")" || exit 1

# An embedding model is optional; with one the project gets a RAG store.
store_id=""
if [ -n "${EMBEDDING_MODEL_NAME:-}" ]; then
    EMBEDDING_PROVIDER_TYPE="${EMBEDDING_PROVIDER_TYPE:-$PROVIDER_TYPE}"
    # The chat URL is inherited by the same provider type, and the chat key only
    # for the same URL as well: one type (custom_openai) covers many providers,
    # and a key must not be sent to another one.
    if [ "$EMBEDDING_PROVIDER_TYPE" = "$PROVIDER_TYPE" ]; then
        EMBEDDING_BASE_URL="${EMBEDDING_BASE_URL:-${PROVIDER_BASE_URL:-}}"
        if [ "$EMBEDDING_BASE_URL" = "${PROVIDER_BASE_URL:-}" ]; then
            EMBEDDING_API_KEY="${EMBEDDING_API_KEY:-${PROVIDER_API_KEY:-}}"
        fi
    fi
    embedding_id="$(ensure_connection "$PROJECT_NAME-embeddings" "$EMBEDDING_PROVIDER_TYPE" \
        "$EMBEDDING_MODEL_NAME" "${EMBEDDING_BASE_URL:-}" "${EMBEDDING_API_KEY:-}")" || exit 1
    store_id="$(id_of /admin/api/rag-stores "$PROJECT_NAME-docs")" || exit 1
    if [ -n "$store_id" ]; then
        log "reusing the RAG store \"$PROJECT_NAME-docs\""
    else
        response="$(NAME="$PROJECT_NAME-docs" ID="$embedding_id" jq -n \
            '{name: env.NAME, embedding_connection_id: (env.ID | tonumber)}' |
            request POST /admin/api/rag-stores)"
        store_id="$(jq -er .id <<<"$response")" || die "the gateway returned no id for the RAG store"
        log "created the RAG store \"$PROJECT_NAME-docs\""
    fi
fi

response="$(NAME="$PROJECT_NAME" CONNECTION="$connection_id" STORE="$store_id" jq -n \
    '{name: env.NAME, model_connection_id: (env.CONNECTION | tonumber)}
     + (if env.STORE == "" then {} else {rag_store_id: (env.STORE | tonumber)} end)' |
    request POST /admin/api/projects)"
key="$(jq -r '.api_key // empty' <<<"$response")"
[ -n "$key" ] || die "the gateway returned no API key"
log "created the project \"$PROJECT_NAME\""
printf 'RAGMUX_API_KEY=%s\n' "$key"
