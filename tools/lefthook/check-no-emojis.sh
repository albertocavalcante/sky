#!/usr/bin/env bash
set -euo pipefail

# Rejects emojis (both literal UTF-8 codepoints and Unicode escape sequences)
# in production source files. Non-emoji typographic/geometric/UI symbols such as
# check mark (U+2713), ballot x (U+2717), bullets, arrows, and box-drawing
# characters stay allowed.

usage() {
  cat <<'EOF' >&2
usage: check-no-emojis.sh (--staged | --tree)
EOF
  exit 2
}

run_perl_scanner() {
  local mode=$1
  perl -CSDA -e '
    use strict;
    use warnings;

    my $mode = shift @ARGV;

    sub is_prod_file {
      my ($path) = @_;
      return 0 if $path =~ m{^(?:docs|examples|vendor|node_modules|dist|out|build|bazel-[^/]*|\.[^/]*)/};
      return 0 if $path =~ m{(?:^|/)(?:testdata|node_modules|vendor|dist|out|build)/};
      return 0 if $path =~ m{^editors/code/src/test/};
      my ($base) = $path =~ m{([^/]+)$};
      return 0 unless defined $base;
      return $base !~ /_test\.go$/ if $base =~ /\.go$/;
      return $base !~ /\.(?:test|spec)\./ if $base =~ /\.(?:tsx?|m?js|cjs)$/;
      return $base !~ /(?:_test\.sh$|^test[-_])/ if $base =~ /\.sh$/;
      return $base !~ /(?:_test\.py$|^test_)/ if $base =~ /\.py$/;
      return 0;
    }

    sub is_forbidden_emoji {
      my ($cp) = @_;
      return 1 if ($cp >= 0x1F000 && $cp <= 0x1FAFF) || ($cp >= 0x1FC00 && $cp <= 0x1FFFF);
      return 1 if $cp == 0xFE0F || $cp == 0x20E3;
      return 1 if $cp == 0x231A || $cp == 0x231B;
      return 1 if $cp >= 0x23E9 && $cp <= 0x23F3;
      return 1 if $cp >= 0x23F8 && $cp <= 0x23FA;
      return 1 if $cp == 0x25FD || $cp == 0x25FE;
      return 1 if $cp >= 0x2600 && $cp <= 0x2604;
      return 1 if $cp == 0x260E || $cp == 0x2611 || $cp == 0x2614 || $cp == 0x2615 || $cp == 0x2618 || $cp == 0x261D;
      return 1 if $cp == 0x2620 || $cp == 0x2622 || $cp == 0x2623 || $cp == 0x2626 || $cp == 0x262A || $cp == 0x262E || $cp == 0x262F;
      return 1 if $cp >= 0x2638 && $cp <= 0x263A;
      return 1 if $cp == 0x2640 || $cp == 0x2642 || ($cp >= 0x2648 && $cp <= 0x2653);
      return 1 if $cp == 0x265F || $cp == 0x2660 || $cp == 0x2663 || $cp == 0x2665 || $cp == 0x2666 || $cp == 0x2668;
      return 1 if $cp == 0x267B || $cp == 0x267E || $cp == 0x267F;
      return 1 if $cp >= 0x2692 && $cp <= 0x2697;
      return 1 if $cp == 0x2699 || $cp == 0x269B || $cp == 0x269C;
      return 1 if $cp == 0x26A0 || $cp == 0x26A1 || $cp == 0x26A7 || $cp == 0x26AA || $cp == 0x26AB;
      return 1 if $cp == 0x26B0 || $cp == 0x26B1 || $cp == 0x26BD || $cp == 0x26BE;
      return 1 if $cp == 0x26C4 || $cp == 0x26C5 || $cp == 0x26C8 || $cp == 0x26CE || $cp == 0x26CF;
      return 1 if $cp == 0x26D1 || $cp == 0x26D3 || $cp == 0x26D4;
      return 1 if $cp == 0x26E9 || $cp == 0x26EA || ($cp >= 0x26F0 && $cp <= 0x26F5) || ($cp >= 0x26F7 && $cp <= 0x26FA) || $cp == 0x26FD;
      return 1 if $cp == 0x2702 || $cp == 0x2705 || ($cp >= 0x2708 && $cp <= 0x270D) || $cp == 0x270F;
      return 1 if $cp == 0x2712 || $cp == 0x2714 || $cp == 0x2716 || $cp == 0x271D || $cp == 0x2721 || $cp == 0x2728;
      return 1 if $cp == 0x2733 || $cp == 0x2734 || $cp == 0x2744 || $cp == 0x2747 || $cp == 0x274C || $cp == 0x274E;
      return 1 if ($cp >= 0x2753 && $cp <= 0x2755) || $cp == 0x2757 || $cp == 0x2763 || $cp == 0x2764;
      return 1 if ($cp >= 0x2795 && $cp <= 0x2797) || $cp == 0x27A1 || $cp == 0x27B0 || $cp == 0x27BF;
      return 1 if $cp == 0x2934 || $cp == 0x2935 || ($cp >= 0x2B05 && $cp <= 0x2B07) || $cp == 0x2B1B || $cp == 0x2B1C || $cp == 0x2B50 || $cp == 0x2B55;
      return 1 if $cp == 0x3030 || $cp == 0x303D || $cp == 0x3297 || $cp == 0x3299;
      return 0;
    }

    my $msg = "emojis are forbidden in production code; use plain ASCII/Unicode symbols and ANSI color helpers instead";
    my $found = 0;

    sub check_line {
      my ($src, $lineno, $line) = @_;
      if ($line =~ /[^\x00-\x7F]/) {
        while ($line =~ /([^\x00-\x7F])/g) {
          my $cp = ord($1);
          if (is_forbidden_emoji($cp)) {
            printf STDERR "%s:%d: emoji U+%04X found; %s\n", $src, $lineno, $cp, $msg;
            $found = 1;
          }
        }
      }
      if (index($line, "\\") >= 0) {
        while ($line =~ /(?<!\\)(?:\\\\)*(\\U([0-9a-fA-F]{8})|\\u\{([0-9a-fA-F]{1,8})\}|\\u([0-9a-fA-F]{4}))/g) {
          my $raw = $1;
          my $hex = defined($2) ? $2 : defined($3) ? $3 : $4;
          my $cp = hex($hex);
          if (is_forbidden_emoji($cp)) {
            printf STDERR "%s:%d: emoji %s found; %s\n", $src, $lineno, $raw, $msg;
            $found = 1;
          }
        }
      }
    }

    if ($mode eq "--staged") {
      my $file = "";
      my $lineno = 0;
      while (my $line = <STDIN>) {
        chomp $line;
        if ($line =~ m{^\+\+\+ b/(.+)$}) {
          $file = is_prod_file($1) ? $1 : "";
        } elsif ($line eq "+++ /dev/null") {
          $file = "";
        } elsif ($line =~ /^\@\@ .*\+(\d+)/) {
          $lineno = $1 + 0;
        } elsif ($line =~ /^\+(.*)$/ && $file ne "") {
          check_line($file, $lineno, $1);
          $lineno++;
        }
      }
    } elsif ($mode eq "--tree") {
      local $/ = "\0";
      while (my $path = <STDIN>) {
        chomp $path;
        next unless is_prod_file($path) && -f $path;
        open my $fh, "<:encoding(UTF-8)", $path or die "open $path: $!\n";
        local $/ = "\n";
        my $lineno = 0;
        while (my $line = <$fh>) {
          $lineno++;
          chomp $line;
          check_line($path, $lineno, $line);
        }
        close $fh;
      }
    }

    exit($found ? 1 : 0);
  ' -- "$mode"
}

case "${1:-}" in
  --staged)
    [ "$#" -eq 1 ] || usage
    git -c core.quotePath=false diff --cached --unified=0 --no-color --diff-filter=ACMR | run_perl_scanner --staged
    ;;
  --tree)
    [ "$#" -eq 1 ] || usage
    git ls-files -z | run_perl_scanner --tree
    ;;
  *)
    usage
    ;;
esac
