#!/bin/sh
set -eu
for page in src/*.html; do
    grep -q "<title>" "$page" || {
        echo "$page has no title"
        exit 1
    }
    grep -q "</html>" "$page" || {
        echo "$page is cut off"
        exit 1
    }
done
echo "pages are well formed"
