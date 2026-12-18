#!/usr/bin/env bash
# check-recipe.test.sh: check-recipe.sh accepts compose.yaml and rejects
# each forbidden variant of it.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
ok=0

"$here/check-recipe.sh" "$here/compose.yaml" || { echo "FAIL: the recipe itself is rejected"; exit 1; }

reject() { # name sed-expression
	sed -e "$2" "$here/compose.yaml" >"$tmp/$1.yaml"
	if "$here/check-recipe.sh" "$tmp/$1.yaml" 2>/dev/null; then
		echo "FAIL: $1 accepted"; ok=1
	fi
}
reject noop-auth 's/-auth-mode=oidc/-auth-mode=noop/'
reject missing-auth '/-auth-mode=/d'
reject literal-secret 's/\${NEBRASKA_OIDC_CLIENT_SECRET:?required}/hunter2/'
reject default-secret 's/\${NEBRASKA_DB_PASSWORD:?required}/${NEBRASKA_DB_PASSWORD:-changeme}/'
reject postgres-port 's/^    healthcheck:/    ports: ["5432:5432"]\n    healthcheck:/'
# Bypasses found in the 003 security review (T067):
reject commented-auth 's/- -auth-mode=oidc/# - -auth-mode=oidc/'
reject second-auth 's/- -auth-mode=oidc/- -auth-mode=oidc\n      - -auth-mode=${NEBRASKA_AUTH:?x}/'
reject prefixed-secret 's/\${NEBRASKA_OIDC_SESSION_SECRET:?required}/hunter2${NEBRASKA_OIDC_SESSION_SECRET:?required}/'
reject url-literal-password 's/nebraska:\${NEBRASKA_DB_PASSWORD:?required}@/nebraska:hunter2@/'
reject renamed-db-port 's/^  postgres:/  db:/;s/^    healthcheck:/    ports: ["5432:5432"]\n    healthcheck:/'
reject db-host-network 's/^    networks: \[internal\]$/    network_mode: host/'
reject db-public-network 's/^    networks: \[internal\]$/    networks: [internal, public]/'
[ "$ok" = 0 ] && echo "check-recipe: all cases pass"
exit "$ok"
