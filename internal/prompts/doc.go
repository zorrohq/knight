// Package prompts manages Knight's editable prompt templates: embedded
// defaults, materialized to disk (normally <data>/prompts/*.md) so a user
// can edit them via $EDITOR, and Go text/template rendering against the
// vars each template documents.
package prompts
