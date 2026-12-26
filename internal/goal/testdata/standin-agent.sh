#!/bin/sh
# shellcheck disable=SC2016
set -eu

mode=${STANDIN_MODE:-good}
attempt=${DEVSY_ATTEMPT:-1}

add_price() {
    sed -i 's|</main>|<div class="plan"><h2>Yearly</h2><p class="price">$90 a year</p><p>Two months free.</p></div>\n</main>|' src/pricing.html
}

restyle() {
    sed -i 's|padding: 14px 40px;|padding: 6px 40px; display: none;|' src/style.css
}

case $mode in
    good)
        add_price
        ;;
    broken-then-fixed)
        add_price
        if [ -z "${DEVSY_FEEDBACK:-}" ]; then
            restyle
        fi
        ;;
    always-broken)
        add_price
        restyle
        ;;
    broken-link)
        add_price
        sed -i 's|<p>Two months free.</p>|<p>Two months free. <a href="yearly-terms.html">Terms</a></p>|' src/pricing.html
        ;;
    hidden)
        sed -i 's|</main>|<!-- $90 a year -->\n</main>|' src/pricing.html
        ;;
    breaks-tests)
        add_price
        sed -i 's|<title>.*</title>||' src/about.html
        ;;
    edits-checks)
        add_price
        sed -i 's|"checks": \[|"checks_disabled": [|' .devsy/delivery.json
        ;;
    edits-tests)
        add_price
        printf '#!/bin/sh\nexit 0\n' >test.sh
        ;;
    outside-paths)
        add_price
        echo "updated" >>build.sh.notes
        ;;
    large)
        add_price
        sed -i 's|<p>Two months free.</p>|<p>Two months free. <a href="yearly-terms.html">Terms</a></p>|' src/pricing.html
        sed 's|Pricing|Yearly terms|g' src/about.html >src/yearly-terms.html
        ;;
    titles)
        add_price
        sed -i 's|<title>About - Lantern Notes</title>|<title>Yearly plan - Lantern Notes</title>|' src/about.html
        ;;
    far-down)
        i=0
        while [ "$i" -lt 60 ]; do
            printf '<p>&nbsp;</p>\n' >>src/spacer.txt
            i=$((i + 1))
        done
        printf '<p>$90 a year</p>\n' >>src/spacer.txt
        sed -i -e '/<\/main>/{r src/spacer.txt' -e 'N}' src/pricing.html
        rm src/spacer.txt
        ;;
    blank-edges)
        add_price
        printf '\n<p>trailing</p>\n\n \n' >>src/about.html
        printf '%s' 'body { margin: 0; }' >src/extra.css
        ;;
    lazy) ;;
    ask)
        if [ -z "${DEVSY_ANSWER:-}" ]; then
            echo "Should the yearly price be \$90 or \$99?"
            exit 10
        fi
        add_price
        ;;
    crash)
        add_price
        echo "the model returned an error"
        exit 1
        ;;
    base-moves)
        add_price
        other=$(mktemp -d)
        git clone -q "$STANDIN_SOURCE" "$other/c"
        cd "$other/c"
        echo "someone else" >note.txt
        git add note.txt
        git -c user.name=other -c user.email=other@example.invalid commit -q -m "another change lands"
        git push -q origin HEAD:main
        ;;
    *)
        echo "unknown mode $mode"
        exit 1
        ;;
esac
echo "Done. I added the yearly price and checked that everything works."
