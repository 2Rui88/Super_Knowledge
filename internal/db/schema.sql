CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_search;

-- Vectors of another dimension cannot be compared with new ones. Keyword search keeps working
-- until the documents are imported again.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_attribute
        WHERE attrelid = to_regclass('kb_index_entries') AND attname = 'embedding' AND NOT attisdropped
            AND format_type(atttypid, atttypmod) <> 'vector(1024)') THEN
        DROP INDEX IF EXISTS kb_vector_idx;
        UPDATE kb_index_entries SET embedding = NULL;
        ALTER TABLE kb_index_entries ALTER COLUMN embedding TYPE vector(1024);
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS kb_libraries (
    tenant_id text NOT NULL,
    id text NOT NULL,
    name text NOT NULL,
    keyword_enabled boolean NOT NULL,
    embedding_model text NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS kb_documents (
    tenant_id text NOT NULL,
    library_id text NOT NULL,
    id text NOT NULL,
    current_version text NOT NULL,
    tags text[] NOT NULL DEFAULT '{}',
    active boolean NOT NULL DEFAULT true,
    PRIMARY KEY (tenant_id, library_id, id),
    FOREIGN KEY (tenant_id, library_id) REFERENCES kb_libraries (tenant_id, id)
);

CREATE TABLE IF NOT EXISTS kb_chunks (
    tenant_id text NOT NULL,
    id text NOT NULL,
    library_id text NOT NULL,
    document_id text NOT NULL,
    version text NOT NULL,
    ordinal integer NOT NULL,
    title text NOT NULL,
    section text NOT NULL,
    body text NOT NULL,
    start_line integer NOT NULL,
    end_line integer NOT NULL,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, library_id, document_id, version, ordinal),
    FOREIGN KEY (tenant_id, library_id, document_id) REFERENCES kb_documents (tenant_id, library_id, id)
);

ALTER TABLE kb_chunks ADD COLUMN IF NOT EXISTS sheet text NOT NULL DEFAULT '';
ALTER TABLE kb_chunks ADD COLUMN IF NOT EXISTS source_rows integer[] NOT NULL DEFAULT '{}';
ALTER TABLE kb_chunks ADD COLUMN IF NOT EXISTS word_meta jsonb;

ALTER TABLE kb_chunks ADD COLUMN IF NOT EXISTS pdf_meta jsonb;

CREATE TABLE IF NOT EXISTS kb_pdf_files (
    tenant text NOT NULL, library text NOT NULL, document text NOT NULL,
    filename text NOT NULL, version text NOT NULL, source_id text NOT NULL, content bytea NOT NULL,
    chunk_count integer NOT NULL DEFAULT 0,
    PRIMARY KEY (tenant,library,document),
    FOREIGN KEY (tenant,library,source_id) REFERENCES kb_documents(tenant_id,library_id,id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS kb_pdf_tasks (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant text NOT NULL, library text NOT NULL, document text NOT NULL,
    page integer NOT NULL CHECK (page>0),
    kind text NOT NULL CHECK (kind IN ('page','scan','image')),
    state text NOT NULL DEFAULT 'pending',
    box float8[] NOT NULL DEFAULT '{0,0,0,0}', jpeg bytea,
    error text NOT NULL DEFAULT '', chunks integer NOT NULL DEFAULT 0,
    FOREIGN KEY (tenant,library,document) REFERENCES kb_pdf_files ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS kb_pdf_pending ON kb_pdf_tasks(kind,id) WHERE state='pending';
CREATE INDEX IF NOT EXISTS kb_pdf_task_document ON kb_pdf_tasks(tenant,library,document);

CREATE TABLE IF NOT EXISTS kb_word_files (
    tenant_id text NOT NULL,
    library_id text NOT NULL,
    document_id text NOT NULL,
    version text NOT NULL,
    filename text NOT NULL,
    content bytea NOT NULL,
    docx bytea,
    figures jsonb NOT NULL,
    warnings jsonb NOT NULL,
    flows jsonb NOT NULL,
    PRIMARY KEY (tenant_id,library_id,document_id,version),
    FOREIGN KEY (tenant_id,library_id,document_id) REFERENCES kb_documents (tenant_id,library_id,id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS kb_workbooks (
    tenant_id text NOT NULL,
    library_id text NOT NULL,
    document_id text NOT NULL,
    version text NOT NULL,
    filename text NOT NULL,
    header_row integer NOT NULL,
    content bytea NOT NULL,
    PRIMARY KEY (tenant_id, library_id, document_id, version),
    FOREIGN KEY (tenant_id, library_id, document_id) REFERENCES kb_documents (tenant_id, library_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS kb_index_entries (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id text NOT NULL,
    knowledge_base_id text NOT NULL,
    knowledge_id text NOT NULL,
    chunk_id text NOT NULL,
    source_id text NOT NULL,
    source_type text NOT NULL CHECK (source_type IN ('chunk', 'question')),
    content text NOT NULL,
    embedding vector(1024),
    embedding_model text NOT NULL DEFAULT '',
    is_enabled boolean NOT NULL DEFAULT true,
    UNIQUE (tenant_id, source_id, source_type),
    FOREIGN KEY (tenant_id, chunk_id) REFERENCES kb_chunks (tenant_id, id)
);

ALTER TABLE kb_index_entries ADD COLUMN IF NOT EXISTS exact_terms text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS kb_exact_terms_idx ON kb_index_entries USING gin (exact_terms)
    WHERE is_enabled AND source_type='chunk';

CREATE INDEX IF NOT EXISTS kb_search_scope_idx
    ON kb_index_entries (tenant_id, knowledge_base_id, knowledge_id) WHERE is_enabled;
CREATE INDEX IF NOT EXISTS kb_keyword_idx ON kb_index_entries
    USING bm25 (id, tenant_id, knowledge_base_id, knowledge_id, chunk_id, content)
    WITH (key_field = 'id', text_fields = '{"content":{"tokenizer":{"type":"chinese_lindera"}}}');
CREATE INDEX IF NOT EXISTS kb_vector_idx ON kb_index_entries
    USING hnsw (embedding vector_cosine_ops) WHERE is_enabled AND embedding IS NOT NULL;

CREATE TABLE IF NOT EXISTS sk_sessions (
    tenant text NOT NULL,
    actor text NOT NULL,
    agent text NOT NULL,
    session text NOT NULL,
    last_sequence bigint NOT NULL DEFAULT 0,
    summary_through bigint NOT NULL DEFAULT 0,
    summary text NOT NULL DEFAULT '',
    PRIMARY KEY (tenant, actor, agent, session)
);

CREATE TABLE IF NOT EXISTS sk_runs (
    id text PRIMARY KEY,
    tenant text NOT NULL,
    actor text NOT NULL,
    agent text NOT NULL,
    session text NOT NULL,
    request_id text NOT NULL,
    question text NOT NULL,
    scope jsonb NOT NULL,
    assistant_id text NOT NULL UNIQUE,
    status text NOT NULL CHECK (status IN ('queued', 'running', 'completed', 'stopped', 'failed')),
    answer text NOT NULL DEFAULT '',
    reason text NOT NULL DEFAULT '',
    usage jsonb NOT NULL DEFAULT '{}',
    event_sequence bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    UNIQUE (tenant, actor, agent, session, request_id),
    FOREIGN KEY (tenant, actor, agent, session) REFERENCES sk_sessions (tenant, actor, agent, session)
);
CREATE INDEX IF NOT EXISTS sk_runs_queue_idx ON sk_runs (created_at) WHERE status = 'queued';
CREATE UNIQUE INDEX IF NOT EXISTS sk_runs_active_idx ON sk_runs (tenant, actor, agent, session)
    WHERE status IN ('queued', 'running');

CREATE TABLE IF NOT EXISTS sk_steps (
    run_id text NOT NULL REFERENCES sk_runs (id),
    round integer NOT NULL,
    position integer NOT NULL,
    call_id text NOT NULL,
    tool text NOT NULL,
    arguments text NOT NULL,
    result jsonb NOT NULL,
    took_ms bigint NOT NULL,
    PRIMARY KEY (run_id, round, position),
    UNIQUE (run_id, call_id)
);

CREATE TABLE IF NOT EXISTS sk_events (
    run_id text NOT NULL REFERENCES sk_runs (id),
    sequence bigint NOT NULL,
    kind text NOT NULL,
    data jsonb NOT NULL,
    PRIMARY KEY (run_id, sequence)
);

CREATE TABLE IF NOT EXISTS sk_history (
    tenant text NOT NULL,
    actor text NOT NULL,
    agent text NOT NULL,
    session text NOT NULL,
    sequence bigint NOT NULL,
    run_id text NOT NULL REFERENCES sk_runs (id),
    message jsonb NOT NULL,
    PRIMARY KEY (tenant, actor, agent, session, sequence),
    FOREIGN KEY (tenant, actor, agent, session) REFERENCES sk_sessions (tenant, actor, agent, session)
);

CREATE TABLE IF NOT EXISTS sk_citations (
    id text PRIMARY KEY,
    run_id text NOT NULL REFERENCES sk_runs (id),
    handle text NOT NULL,
    tenant text NOT NULL,
    chunk_id text NOT NULL,
    UNIQUE (run_id, handle),
    FOREIGN KEY (tenant, chunk_id) REFERENCES kb_chunks (tenant_id, id)
);

-- Flow nodes a citation names, kept for look-back highlighting; absent for other sources.
ALTER TABLE sk_citations ADD COLUMN IF NOT EXISTS nodes jsonb NOT NULL DEFAULT '[]';
