package agent

import _ "embed"

//go:embed prompts/system.txt
var systemPrompt string

//go:embed prompts/search.txt
var searchPrompt string

//go:embed prompts/read.txt
var readPrompt string

//go:embed prompts/final.txt
var finalPrompt string

//go:embed prompts/repair.txt
var repairPrompt string

//go:embed prompts/summary.txt
var SummaryPrompt string
