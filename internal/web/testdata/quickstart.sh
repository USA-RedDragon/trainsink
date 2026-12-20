curl -i http://localhost:8080/v1/batch \
  -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  -H 'Content-Type: application/json' \
  --data-binary @- <<'JSON'
{"run":{"name":"quickstart","lane":"demo"},"step":1,"metrics":{"loss":0.25}}
JSON
