#!/usr/bin/env bash
# check-recipe.sh: guards the Nebraska recipe (constitution IV, task T048).
# Fails when compose.yaml:
#   - runs Nebraska without exactly one -auth-mode=oidc|github (or with noop);
#   - gives a secret a literal or default value instead of ${VAR:?...};
#   - lets a postgres service publish a port, use host networking or join
#     the public network.
# A guard against mistakes in this file, not a security control: it does not
# see compose overrides or the deployed environment.
# Usage: check-recipe.sh [compose.yaml]
set -euo pipefail

file=${1:-"$(dirname "$0")/compose.yaml"}
fail=0
err() { echo "check-recipe: $*" >&2; fail=1; }

[ -f "$file" ] || { echo "check-recipe: $file not found" >&2; exit 1; }

# Comments never count: drop full-line and trailing comments first.
clean=$(sed -e '/^[[:space:]]*#/d' -e 's/[[:space:]]#.*$//' "$file")

# 1. Authentication: exactly one, literal -auth-mode=oidc|github (Go's flag
# package lets a later flag win, and an interpolated mode could be noop).
if grep -Eiq '\bnoop\b' <<<"$clean"; then
	err "noop auth mode is not allowed"
fi
modes=$(grep -Eo -- '-auth-mode[= ][^[:space:]"]*' <<<"$clean" || true)
if [ "$(grep -c . <<<"$modes" || true)" != 1 ] || ! grep -Eqx -- '-auth-mode=(oidc|github)' <<<"$modes"; then
	err "nebraska must run with exactly one literal -auth-mode=oidc or -auth-mode=github"
fi

# 2. Secrets: a secret value is exactly ${VAR:?...}; inside a URL, only the
# password may be secret and it too must be ${VAR:?...}.
secret_re='(secret|password|passwd|crypt-key|client-id|DB_URL|_KEY)'
required_re='\$\{[A-Z0-9_]+:\?[^}]*\}'
while IFS= read -r line; do
	[ -n "$line" ] || continue
	value=${line#*[=:]}
	shown=$(sed 's/^[[:space:]]*//' <<<"$line")
	rest=$(sed -E "s/$required_re//g; s/[[:space:]\"']//g" <<<"$value")
	if grep -Eq '\$\{[A-Z0-9_]+:?-' <<<"$value"; then
		err "secret with a default value: $shown"
	elif ! grep -Eq "$required_re" <<<"$value"; then
		err "secret without \${VAR:?} interpolation: $shown"
	elif [[ $value == *://* ]]; then
		grep -Eq '://[^/@:]*:[^/@]+@' <<<"$rest" && err "URL with a literal password: $shown"
	elif [ -n "$rest" ]; then
		err "secret with literal text around \${VAR:?}: $shown"
	fi
done < <(grep -Ei "$secret_re" <<<"$clean" || true)

# 3. The database (any service running a postgres image, whatever its name)
# publishes no port, uses no host networking and stays off the public network.
if awk '
	function flush() {
		if (block ~ /image:[^\n]*postgres/ &&
			block ~ /\n[[:space:]]+(ports|network_mode)[[:space:]]*:|public/) bad = 1
		block = ""
	}
	/^[^[:space:]]/ { flush(); insvc = ($0 ~ /^services:/); next }
	insvc && /^  [^[:space:]]/ { flush() }
	insvc { block = block "\n" $0 }
	END { flush(); exit !bad }' <<<"$clean"; then
	err "the postgres service must not publish ports, use host networking or join the public network"
fi

exit "$fail"
