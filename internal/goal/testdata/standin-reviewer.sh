#!/bin/sh
set -eu
if grep -q "^+.*a year" "$DEVSY_PATCH" && ! grep -q "^+.*<!--" "$DEVSY_PATCH"; then
    echo "approve: the patch adds a visible yearly price"
    exit 0
fi
echo "reject: the patch does not add a visible yearly price"
exit 1
