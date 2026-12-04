#!/usr/bin/env bash
# Tests unitaires de scripts/extract_pi_usage.py, sans dépendance (pas de
# réseau, pas de GitHub) : on nourrit le script avec des événements NDJSON
# synthétiques calqués sur la forme observée de pi --mode json. Règle : un
# message assistant compte une seule fois, via son événement de fin
# (`message_end` porte `message.usage`) ; les `message_update` répètent le
# cumul du message en cours et `turn_end`/`agent_end` le ré-embarquent, ils
# ne doivent pas être recomptés.
# Run: bash tests/extract_pi_usage_test.sh
set -euo pipefail

cd "$(dirname "$0")/.."

# t <attendu> <entrée> : le script doit imprimer exactement <attendu>.
t() {
  local expected=$1 input=$2 got
  got=$(printf '%s' "$input" | python3 -I scripts/extract_pi_usage.py)
  if [ "$got" != "$expected" ]; then
    echo "ÉCHEC : attendu «$expected», obtenu «$got»" >&2
    exit 1
  fi
  echo "ok : $expected"
}

# 1. deux messages assistant terminés (100/10 puis 200/20) : la somme, une
#    seule fois par message. Les message_update intermédiaires répètent le
#    cumul du message, turn_end ré-embarque le dernier : rien de tout ça ne
#    doit être recompté.
sample=$'{"type":"message_update","usage":{"input":100,"output":10,"cacheRead":0}}\n{"type":"message_update","usage":{"input":100,"output":10,"cacheRead":0}}\n{"type":"message_end","message":{"role":"assistant","usage":{"input":100,"output":10,"cacheRead":0}}}\n{"type":"message_update","usage":{"input":200,"output":20,"cacheRead":0}}\n{"type":"message_end","message":{"role":"assistant","usage":{"input":200,"output":20,"cacheRead":0}}}\n{"type":"turn_end","message":{"role":"assistant","usage":{"input":200,"output":20,"cacheRead":0}}}\n'
t "300 30" "$sample"

# 2. cacheRead est facturé : INPUT = input + cacheRead.
t "150 10" $'{"type":"message_end","message":{"role":"assistant","usage":{"input":100,"output":10,"cacheRead":50}}}\n'

# 3. un message_end non assistant (outil, système) ne compte pas.
t "0 0" $'{"type":"message_end","message":{"role":"toolResult","usage":{"input":100,"output":10,"cacheRead":0}}}\n'

# 4. entrée non JSON : "0 0".
t "0 0" "pas du json du tout"

echo "extract_pi_usage : 4 cas OK"
