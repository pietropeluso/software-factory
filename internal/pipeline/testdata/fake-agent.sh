#!/bin/sh
# Scripted stand-in for an AI agent, used by the end-to-end tests.
# Role comes from FACTORY_ROLE, the prompt from stdin, the working directory is the worktree.
prompt=$(cat)
[ -n "$FAKE_DELAY" ] && sleep "$FAKE_DELAY"
fence='```'

case "$FACTORY_ROLE" in
spec)
  printf '# Greeter\n## Summary\nAdd a greeter.\n## Requirements\nR1 Greet returns hi.\n'
  case "$prompt" in *"## Human feedback"*) echo "## Revised per feedback" ;; esac
  ;;
planner)
  echo "## Design"
  echo "Two independent helpers, then one task that uses both."
  echo "${fence}json"
  if [ "$FAKE_MODE" = "conflict" ]; then
    cat <<'JSON'
{"title":"Add shared helpers","tasks":[
 {"id":"t1","title":"one","description":"write shared.go with One","files":["one.go"],"depends_on":[]},
 {"id":"t2","title":"two","description":"write shared.go with Two","files":["two.go"],"depends_on":[]}]}
JSON
  else
    cat <<'JSON'
{"title":"Add greeter and adder","tasks":[
 {"id":"t1","title":"greet","description":"add Greet","files":["greet.go"],"depends_on":[]},
 {"id":"t2","title":"add","description":"add Add","files":["add.go"],"depends_on":[]},
 {"id":"t3","title":"use","description":"use both","files":["use.go"],"depends_on":["t1","t2"]}]}
JSON
  fi
  echo "${fence}"
  ;;
implementer)
  case "$prompt" in
    *"## Your task: resolve a merge conflict"*)
      printf 'package main\n\nfunc One() int { return 1 }\n\nfunc Two() int { return 2 }\n' > shared.go ;;
    *"## Your task: fix these problems"*)
      printf "\n// reviewed\n" >> use.go ;;
    *"**t1: one"*)
      printf 'package main\n\nfunc One() int { return 1 }\n' > shared.go ;;
    *"**t2: two"*)
      printf 'package main\n\nfunc Two() int { return 2 }\n' > shared.go ;;
    *"**t1:"*)
      printf 'package main\n\nfunc Greet() string { return "hi" }\n' > greet.go ;;
    *"**t2:"*)
      printf 'package main\n\nfunc Add(a, b int) int { return a + b }\n' > add.go ;;
    *"**t3:"*)
      printf 'package main\n\nfunc Use() string {\n\t_ = Add(1, 2)\n\treturn Greet()\n}\n' > use.go ;;
  esac
  echo "implemented"
  ;;
tester)
  if [ "$FAKE_MODE" != "conflict" ]; then
    printf 'package main\n\nimport "testing"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal("bad")\n\t}\n}\n' > add_test.go
  fi
  echo "tests written"
  ;;
reviewer)
  echo "${fence}json"
  if [ -f "$FAKE_STATE/reviewed" ] || [ "$FAKE_MODE" = "conflict" ]; then
    echo '{"findings":[{"severity":"minor","title":"naming nit","detail":"consider a better name"}]}'
  else
    touch "$FAKE_STATE/reviewed"
    echo '{"findings":[{"severity":"blocking","title":"missing comment","file":"use.go:3","detail":"document Use"}]}'
  fi
  echo "${fence}"
  ;;
security)
  echo "${fence}json"
  echo '{"findings":[]}'
  echo "${fence}"
  ;;
docs)
  echo "Docs updated." >> README.md
  echo "docs done"
  ;;
*)
  echo "unknown role $FACTORY_ROLE" >&2
  exit 1
  ;;
esac
