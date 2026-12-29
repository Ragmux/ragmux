#!/usr/bin/env bash
# Builds the benchmark stack, measures it and writes benchmarks/out/results.json
# and results.md. `make bench` runs this; the knobs are environment variables,
# listed in benchmarks/README.md. Needs Docker with Compose 2.17 or later.
set -euo pipefail

dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(dirname "$dir")"
out="$dir/out"
tools_image="ragmux-bench/tools:latest"
project="ragmux-bench"
# Removes the stack without the compose file, which needs the secrets of the run.
remove_command="docker compose -p $project down --volumes --remove-orphans"

log() { printf 'bench: %s\n' "$*" >&2; }
die() { log "error: $*"; exit 1; }

command -v docker >/dev/null || die "docker is not installed"
docker compose version >/dev/null || die "docker compose is not available"
docker info >/dev/null || die "the Docker daemon is not reachable"

# Checked here so that a typo fails before the images are built.
export BENCH_DURATION="${BENCH_DURATION:-30s}"
[[ "$BENCH_DURATION" =~ ^([0-9]+(ms|s|m|h))+$ ]] || die "BENCH_DURATION must look like 30s or 2m, got '$BENCH_DURATION'"
idle_seconds="${BENCH_IDLE_SECONDS:-15}"
[[ "$idle_seconds" =~ ^[0-9]+$ ]] || die "BENCH_IDLE_SECONDS must be a number of seconds, got '$idle_seconds'"

# Throwaway secrets: the stack and its volumes are removed when the run ends.
random_hex() { od -An -N"$1" -tx1 /dev/urandom | tr -d ' \n'; }
BENCH_PG_PASSWORD="$(random_hex 16)"
BENCH_SECRET_KEY="$(random_hex 32)"
BENCH_ADMIN_PASSWORD="$(random_hex 16)"
BENCH_UID="$(id -u)"
BENCH_GID="$(id -g)"
VERSION="${VERSION:-$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo dev)}"
export BENCH_PG_PASSWORD BENCH_SECRET_KEY BENCH_ADMIN_PASSWORD BENCH_UID BENCH_GID VERSION
commit="$(git -C "$root" rev-parse HEAD 2>/dev/null || true)"

# -p, not only the name in the file: COMPOSE_PROJECT_NAME in the environment
# overrides that name, and the `down` below would then remove the containers of
# another project.
compose() {
  docker compose -p "$project" -f "$dir/docker-compose.bench.yml" --profile tools --profile aio "$@"
}

cleanup() {
  status=$?
  if [ "$status" -ne 0 ]; then
    log "failed; last lines of the containers:"
    compose logs --no-color --tail 40 ragmux postgres mockupstream aio >&2 || true
  fi
  local output
  if [ "${BENCH_KEEP:-}" = "1" ]; then
    log "BENCH_KEEP=1: the stack is left running; remove it with: $remove_command"
  elif ! output="$(compose down --volumes --remove-orphans 2>&1)"; then
    printf '%s\n' "$output" >&2
    log "could not remove the stack; remove it with: $remove_command"
  fi
  exit "$status"
}

# The report of an earlier run must not pass for this one's. The directory
# ignores itself, so results never show up in git.
mkdir -p "$out"
printf '*\n' >"$out/.gitignore"
rm -f "$out/results.json" "$out/results.md"

trap cleanup EXIT
compose down --volumes --remove-orphans >/dev/null 2>&1 || true

log "building images (version $VERSION)"
compose build ragmux mockupstream aio

container() { compose ps -q "$1"; }
memory_of() { docker stats --no-stream --format '{{.MemUsage}}' "$1"; }
image_bytes_of() { docker image inspect --format '{{.Size}}' "$(docker inspect --format '{{.Image}}' "$1")"; }

log "measuring the all-in-one container at idle (${idle_seconds}s)"
compose up -d --wait aio
sleep "$idle_seconds"
aio_id="$(container aio)"
aio_mem="$(memory_of "$aio_id")"
aio_image="$(image_bytes_of "$aio_id")"
compose rm --stop --force --volumes aio

log "starting the split stack and measuring it at idle (${idle_seconds}s)"
compose up -d --wait postgres mockupstream ragmux
sleep "$idle_seconds"
gateway_id="$(container ragmux)"
postgres_id="$(container postgres)"
# The gateway image is distroless, so its process is read from a second
# container that joins the PID namespace; the gateway is PID 1 there.
gateway_rss="$(docker run --rm --pid="container:$gateway_id" --entrypoint cat "$tools_image" /proc/1/status |
  awk '$1 == "VmRSS:" { print $2 }')"
[ -n "$gateway_rss" ] || die "could not read the gateway's resident set size"
gateway_mem="$(memory_of "$gateway_id")"
postgres_mem="$(memory_of "$postgres_id")"
gateway_image="$(image_bytes_of "$gateway_id")"
postgres_image="$(image_bytes_of "$postgres_id")"

# macOS answers the first command, Linux the second; some ARM kernels neither.
host_cpu="$(sysctl -n machdep.cpu.brand_string 2>/dev/null ||
  awk -F': ' '/^model name/ { print $2; exit }' /proc/cpuinfo 2>/dev/null || true)"
engine() { docker info --format "$1"; }

facts=(
  "version=$VERSION"
  "commit=$commit"
  "idle_seconds=$idle_seconds"
  "gateway_rss_kb=$gateway_rss"
  "gateway_mem=$gateway_mem"
  "postgres_mem=$postgres_mem"
  "aio_mem=$aio_mem"
  "gateway_image_bytes=$gateway_image"
  "postgres_image_bytes=$postgres_image"
  "aio_image_bytes=$aio_image"
  "host_cpu=$host_cpu"
  "engine_cpus=$(engine '{{.NCPU}}')"
  "engine_memory_bytes=$(engine '{{.MemTotal}}')"
  "engine_version=$(engine '{{.ServerVersion}}')"
  "engine_os=$(engine '{{.OperatingSystem}}')"
  "engine_arch=$(engine '{{.Architecture}}')"
  "storage_driver=$(engine '{{.Driver}}')"
)
fact_flags=()
for fact in "${facts[@]}"; do
  fact_flags+=(-fact "$fact")
done

log "seeding and loading ($BENCH_DURATION per scenario)"
compose run --rm -T bench "${fact_flags[@]}"

cat "$out/results.md"
log "results in $out"
