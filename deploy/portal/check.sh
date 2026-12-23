#!/usr/bin/env bash
# Checks an installation from outside: ./check.sh https://gatex.example.com
set -uo pipefail
url=${1:?address}
failed=0

report() { if [ "$1" = ok ]; then echo "  ok    $2"; else echo "  FAIL  $2"; failed=1; fi; }
status() { # name, expected status, path
  local got
  got=$(curl -s -o /dev/null -m 20 -w '%{http_code}' "$url$3")
  [ "$got" = "$2" ] && report ok "$1" || report fail "$1: $got, expected $2 ($3)"
}
holds() { # name, expected text, path
  curl -s -m 20 "$url$3" | grep -q "$2" && report ok "$1" || report fail "$1: no $2 ($3)"
}
lacks() { # name, forbidden text, path
  curl -s -m 20 "$url$3" | grep -qi "$2" && report fail "$1: found $2 ($3)" || report ok "$1"
}
closed() { # name, expected reason, path
  curl -s -m 20 -H 'Content-Type: application/json' -d '{"email":"check@example.com","password":"check-Pass-1234"}' "$url$3" |
    grep -q "$2" && report ok "$1" || report fail "$1: no $2 ($3)"
}

status "GateX is up" 200 /health
status "sign-in page" 200 /portal/gatex/login
holds "GateX uses the shared sign-in" '"shared_session":true' /portal/gatex/api/v1/gatex/auth/login-options
holds "AIStack sends people to GateX to sign in" '"login_url":"/portal/gatex/login"' /portal/aistack/api/v1/config/public
holds "AIStack's pages" 'aistack-micro.js' /remotes/aistack/micro.html
status "AIStack's script" 200 /remotes/aistack/aistack-micro.js
holds "GateX serves a Classic entry script" 'src="/gatex/assets/main-.*entry' /gatex/
lacks "GateX has no module script" 'type="module"' /gatex/
status "GateX refuses strangers" 401 /gatex/api/v1/gatex/auth/me
status "AIStack refuses strangers" 401 /token/api/v1/users/me
status "gateway refuses calls without a key" 401 /v1/models
closed "GateX takes no sign-ups" REGISTRATION_DISABLED /gatex/api/v1/auth/register
closed "AIStack takes no sign-ups" AUTH_REGISTRATION_DISABLED /token/api/v1/auth/register
exit $failed
