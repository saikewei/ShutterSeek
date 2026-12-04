#!/bin/sh
# Execute only through the release workflow; never source an environment file as shell code.
set -eu
release_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
project_dir=${SHUTTERSEEK_DEPLOY_PROJECT_DIR:-/volume1/docker/ShutterSeek}
: "${DEPLOY_SHA:?DEPLOY_SHA is required}"
case "$DEPLOY_SHA" in *[!0-9a-f]*|"") echo "Invalid release revision" >&2; exit 1;; esac
[ "${#DEPLOY_SHA}" -eq 40 ] || { echo "Invalid release revision" >&2; exit 1; }
export IMAGE_TAG="$DEPLOY_SHA"
compose() {
  docker compose --project-name shutterseek --project-directory "$project_dir" --env-file "$project_dir/.env" --file "$release_dir/docker-compose.yml" "$@"
}
docker compose up --help | grep -q -- --wait-timeout || {
  echo "Docker Compose with health waiting is required" >&2; exit 1;
}
configuration=$(compose --profile creations --profile local-embed --profile qqbot --profile faces config)
enabled=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_CREATIONS_ENABLED:" {value=$2; gsub(/["\047]/,"",value); print value; exit}')
case "$enabled" in true|false) ;; *) echo "Cannot resolve production creation switch" >&2; exit 1;; esac
local_embed=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_LOCAL_EMBED_ENABLED:" {value=$2; gsub(/["\047]/,"",value); print value; exit}')
if [ -z "$local_embed" ]; then local_embed=false; fi
case "$local_embed" in true|false) ;; *) echo "Cannot resolve production local embedding switch" >&2; exit 1;; esac
qqbot_enabled=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_QQBOT_ENABLED:" {value=$2; gsub(/["\047]/,"",value); print value; exit}')
if [ -z "$qqbot_enabled" ]; then qqbot_enabled=false; fi
case "$qqbot_enabled" in true|false) ;; *) echo "Cannot resolve production qqbot switch" >&2; exit 1;; esac
faces_enabled=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_FACES_ENABLED:" {value=$2; gsub(/["\047]/,"",value); print value; exit}')
case "$faces_enabled" in true|false) ;; *) echo "Cannot resolve production faces switch" >&2; exit 1;; esac
faces_worker=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_FACES_WORKER_ENABLED:" {value=$2; gsub(/["\047]/,"",value); print value; exit}')
case "$faces_worker" in true|false) ;; *) echo "Cannot resolve production face worker switch" >&2; exit 1;; esac
profiles=""
services="shutterseek"
if [ "$local_embed" = true ]; then
  profiles="local-embed"
  services="$services embedding"
fi
if [ "$enabled" = true ]; then
  configured=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_CREATIONS_MODEL_KEY:" {value=$0; sub(/^[^:]*:[[:space:]]*/,"",value); gsub(/["\047]/,"",value); if (length(value)>0 && value!="null") print "yes"; exit}')
  [ "$configured" = yes ] || { echo "Production creation model configuration is missing" >&2; exit 1; }
  if [ -n "$profiles" ]; then
    profiles="$profiles,creations"
  else
    profiles="creations"
  fi
  services="$services agent"
fi
if [ "$qqbot_enabled" = true ]; then
  qqbot_llm=$(printf '%s\n' "$configuration" | awk '$1=="QQBOT_LLM_API_KEY:" {value=$0; sub(/^[^:]*:[[:space:]]*/,"",value); gsub(/["\047]/,"",value); if (length(value)>0 && value!="null") print "yes"; exit}')
  qqbot_tok=$(printf '%s\n' "$configuration" | awk '$1=="SHUTTERSEEK_BOT_PUBLIC_TOKEN:" {value=$0; sub(/^[^:]*:[[:space:]]*/,"",value); gsub(/["\047]/,"",value); if (length(value)>0 && value!="null") print "yes"; exit}')
  [ "$qqbot_llm" = yes ] && [ "$qqbot_tok" = yes ] || { echo "Production qqbot configuration is missing" >&2; exit 1; }
  if [ -n "$profiles" ]; then
    profiles="$profiles,qqbot"
  else
    profiles="qqbot"
  fi
  services="$services qqbot"
fi
if [ "$faces_enabled" = true ] && [ "$faces_worker" = true ]; then
  profiles="${profiles:+$profiles,}faces"
  services="$services faces"
fi
if [ -n "$profiles" ]; then
  export COMPOSE_PROFILES="$profiles"
else
  unset COMPOSE_PROFILES
fi
unset configuration
compose config --quiet
# Explicit services activate optional profiles; --remove-orphans stops
# previously running optional services (such as local embedding) when disabled.
compose pull $services
compose up --detach --wait --wait-timeout 240 --remove-orphans $services
compose ps
if [ "$enabled" = true ]; then
  agent_logs=$(compose logs --no-color --since 5m agent)
  printf '%s\n' "$agent_logs" | grep -q 'event=agent_ready' || {
    echo "Agent startup log unavailable" >&2; exit 1;
  }
  printf '%s\n' "$agent_logs" | grep -q 'event=heartbeat' || {
    echo "Agent heartbeat log unavailable" >&2; exit 1;
  }
  printf '%s\n' "$agent_logs" | grep -E 'event=agent_ready|event=heartbeat' | tail -n 3
  unset agent_logs
fi
printf '%s\n' "$DEPLOY_SHA" > "$release_dir/deployed-revision"
echo "Release $DEPLOY_SHA healthy"
