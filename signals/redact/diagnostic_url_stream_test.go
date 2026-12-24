package redact

func urlChunks(input string, size int) []string {
	var chunks []string
	for start := 0; start < len(input); start += size {
		chunks = append(chunks, input[start:min(start+size, len(input))])
	}
	return chunks
}
