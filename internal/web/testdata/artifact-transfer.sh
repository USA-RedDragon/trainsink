url="${TRAINSINK_URL:-http://localhost:8080}/v1/artifacts/trial-1/checkpoint/2048/example.bin"
printf 'example checkpoint' > example.bin
curl --fail --silent --show-error -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  -H "X-Content-SHA256: $(sha256sum example.bin | cut -d ' ' -f 1)" \
  --upload-file example.bin "$url"
curl --fail --silent --show-error -H "Authorization: Bearer ${TRAINSINK_TOKENS}" \
  --output restored.bin "$url"
cmp example.bin restored.bin
