#!/bin/sh
set -eu
curl -fsS "$DEVSY_URL/pricing.html" >/dev/null
if [ "${STANDIN_PLAN:-good}" = weak ]; then
	cat <<'JSON'
{"checks": [{"name": "pricing-page-loads", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q Pricing"}], "pages": []}
JSON
	exit 0
fi
cat <<'JSON'
{
  "checks": [{"name": "yearly-price-shown", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q '90 a year'"}],
  "pages": ["/pricing.html"],
  "notes": "The goal names one page and one price."
}
JSON
