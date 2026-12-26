#!/bin/sh
set -eu
if [ -n "${DEVSY_URL:-}" ]; then
    curl -fsS "$DEVSY_URL/pricing.html" >/dev/null
fi
if [ -n "${DEVSY_PLAN_FILE:-}" ]; then
    exec >"$DEVSY_PLAN_FILE"
fi
if [ "${STANDIN_PLAN:-good}" = weak ]; then
    cat <<'JSON'
{"checks": [{"name": "pricing-page-loads", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q Pricing"}], "pages": []}
JSON
    exit 0
fi
if [ "${STANDIN_PLAN:-good}" = mixed ]; then
    cat <<'JSON'
{"checks": [{"name": "yearly-price-shown", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q '90 a year'"}, {"name": "monthly-price-kept", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q Pricing"}], "pages": ["/pricing.html"]}
JSON
    exit 0
fi
if [ "${STANDIN_PLAN:-good}" = impossible ]; then
    cat <<'JSON'
{"checks": [{"name": "source-link-kept", "run": "curl -fsS \"$DEVSY_URL/pricing.html\" | grep -q 'pricing.njk'"}], "pages": ["/pricing.html"]}
JSON
    exit 0
fi
if [ "${STANDIN_PLAN:-good}" = second ]; then
    cat <<'JSON'
{"checks": [{"name": "two-yearly-plans", "run": "test \"$(curl -fsS \"$DEVSY_URL/pricing.html\" | grep -c '90 a year')\" = 2"}], "pages": ["/pricing.html"]}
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
