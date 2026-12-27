set -uo pipefail
mkdir -p shots; OUT=$PWD/shots
sw_vers; swift .github/shots/hidpi.swift 2>&1 | tail -40
python3 .github/shots/patch.py; git diff --stat
xcodebuild -project menubar/menubar/menubar.xcodeproj -scheme menubar -configuration Debug PRODUCT_NAME=Framelog \
  CONFIGURATION_BUILD_DIR="$PWD/build/shots" CODE_SIGN_IDENTITY= CODE_SIGNING_REQUIRED=NO CODE_SIGNING_ALLOWED=NO build > /tmp/b.log 2>&1
cp /tmp/b.log shots/build.log; grep -E "error:|BUILD" /tmp/b.log | sort -u; APP=build/shots/Framelog.app/Contents/MacOS/Framelog
( scripts/test-swift.sh CODE_SIGN_STYLE=Manual CODE_SIGN_IDENTITY=- DEVELOPMENT_TEAM= > shots/tests.log 2>&1; echo "tests exit $?" | tee -a shots/tests.log )
[ -x "$APP" ] || { tail -30 /tmp/b.log; exit 1; }
shot() { # name style state page
  rm -f /tmp/frame.txt
  "$APP" -FramelogDemo YES -FramelogDemoState "$3" -FramelogDemoPage "$4" -AppleInterfaceStyle "$2" > /tmp/app.log 2>&1 &
  local pid=$!; sleep 6
  read -r x y w h s < /tmp/frame.txt || cat /tmp/app.log
  echo "$1 $x $y $w $h scale $s"
  screencapture -x -R "$((x-40)),$((y-40)),$((w+80)),$((h+80))" "$OUT/$1.png"
  [ "$1" = safe-light ] && screencapture -x "$OUT/full.png"
  kill $pid; wait $pid 2>/dev/null
}
for st in Light Dark; do k=$(echo $st | tr A-Z a-z)
  for s in found working safe unplugged damaged update; do shot "$s-$k" $st $s home; done
  shot "receipt-$k" $st safe receipt
  shot "settings-$k" $st safe settings
  shot "library-$k" $st damaged library
done
ls -l shots
