#!/bin/bash
# Undo claude-switch: turn the profile that Claude Desktop currently uses back
# into a real ~/Library/Application Support/Claude folder.
#
#   restore-original.sh --dry-run    show what would happen, change nothing
#   restore-original.sh              restore (quits Claude Desktop first)
#   restore-original.sh --cleanup    restore, then move the other profiles and
#                                    ~/.claude-switch to the Trash
#
# A compatibility symlink is left at the profile's old path so sessions and
# worktrees that recorded that path keep working.
set -euo pipefail

DRY=0; CLEANUP=0
for a in "$@"; do
  case "$a" in
    --dry-run) DRY=1 ;;
    --cleanup) CLEANUP=1 ;;
    *) echo "Tham số không hợp lệ: $a" >&2; exit 2 ;;
  esac
done

DATA="$HOME/Library/Application Support/Claude"
SWITCH_DIR="$HOME/.claude-switch"
STAMP="$(date +%Y%m%d-%H%M%S)"

run() { if [ "$DRY" = 1 ]; then echo "  [dry-run] $*"; else "$@"; fi; }
die() { echo "Lỗi: $*" >&2; exit 1; }
# Read ps fully first: with pipefail, `ps | grep -q` can fail on SIGPIPE.
claude_running() { local p; p="$(ps -axo command=)"; grep -qF '/Applications/Claude.app/Contents/MacOS/Claude' <<<"$p"; }

[ -L "$DATA" ] || die "$DATA không phải symlink; có vẻ đã ở trạng thái gốc. Không làm gì."
TARGET="$(readlink "$DATA")"
[ -d "$TARGET" ] && [ ! -L "$TARGET" ] || die "symlink trỏ tới '$TARGET' nhưng đó không phải thư mục thật."
PROFILES_DIR="$(dirname "$TARGET")"

echo "Thư mục dữ liệu: $DATA"
echo "  -> đang trỏ tới profile: $TARGET ($(du -sh "$TARGET" | cut -f1))"

if claude_running; then
  echo "Claude Desktop đang chạy, đang yêu cầu thoát..."
  if [ "$DRY" = 0 ]; then
    osascript -e 'tell application "Claude" to quit' || true
    for _ in $(seq 1 40); do claude_running || break; sleep 0.5; done
    claude_running && die "Claude Desktop chưa thoát. Hãy thoát hẳn (Cmd+Q) rồi chạy lại."
  fi
fi

echo "1. Thay symlink bằng thư mục thật"
run rm "$DATA"   # removes the symlink only
if [ "$DRY" = 0 ] && ! mv "$TARGET" "$DATA"; then
  ln -s "$TARGET" "$DATA"
  die "không chuyển được thư mục; đã đặt lại symlink như cũ."
fi
[ "$DRY" = 1 ] && echo "  [dry-run] mv $TARGET $DATA"

echo "2. Để lại symlink tương thích tại đường dẫn cũ"
run ln -s "$DATA" "$TARGET"

echo "3. Bỏ $SWITCH_DIR khỏi allowed_directories của extension Filesystem"
FS_CFG="$DATA/Claude Extensions Settings/ant.dir.ant.anthropic.filesystem.json"
[ "$DRY" = 1 ] && FS_CFG="$TARGET/Claude Extensions Settings/ant.dir.ant.anthropic.filesystem.json"
if [ -f "$FS_CFG" ]; then
  /usr/bin/python3 - "$FS_CFG" "$SWITCH_DIR" "$DRY" <<'PY'
import json, os, sys
path, drop, dry = sys.argv[1], sys.argv[2], sys.argv[3] == "1"
with open(path) as f:
    cfg = json.load(f)
dirs = cfg.get("userConfig", {}).get("allowed_directories", [])
kept = [d for d in dirs if d not in (drop, drop + "/handoffs")]
if kept == dirs:
    print("  (không có gì cần bỏ)")
elif dry:
    print(f"  [dry-run] allowed_directories: {dirs} -> {kept}")
else:
    cfg["userConfig"]["allowed_directories"] = kept
    tmp = path + ".tmp"
    with open(tmp, "w") as f:
        json.dump(cfg, f, indent=2)
    os.chmod(tmp, os.stat(path).st_mode & 0o777)
    os.replace(tmp, path)
    print(f"  allowed_directories: {kept}")
PY
else
  echo "  (không có file cấu hình)"
fi

if [ "$CLEANUP" = 1 ]; then
  echo "4. Chuyển profile khác và $SWITCH_DIR vào Thùng rác"
  for p in "$PROFILES_DIR"/*; do
    [ "$p" = "$TARGET" ] && continue
    [ -L "$p" ] && continue
    [ -d "$p" ] || continue
    run mv "$p" "$HOME/.Trash/$(basename "$p")-$STAMP"
  done
  [ -d "$SWITCH_DIR" ] && run mv "$SWITCH_DIR" "$HOME/.Trash/.claude-switch-$STAMP"
else
  echo "4. Giữ nguyên các profile khác và $SWITCH_DIR (thêm --cleanup để chuyển vào Thùng rác)"
fi

if [ "$DRY" = 0 ]; then
  echo "Đang mở Claude Desktop..."
  open -a Claude
  echo "✓ Xong. $DATA giờ là thư mục thật."
else
  echo "Dry-run xong, chưa thay đổi gì."
fi
