-- name: InsertBlob :exec
INSERT INTO blobs (sha256, size, content_type, created_at) VALUES (@sha256, @size, @content_type, @now)
ON CONFLICT (sha256) DO NOTHING;

-- name: BlobExists :one
SELECT EXISTS (SELECT 1 FROM blobs WHERE sha256 = $1);

-- name: ExistingBlobs :many
SELECT sha256 FROM blobs WHERE sha256 = ANY(@sums::bytea[]);

-- name: AnyBlob :one
SELECT EXISTS (SELECT 1 FROM blobs);

-- name: CreateAttachment :one
INSERT INTO attachments (issue_id, uploader_id, blob_sha256, name, created_at)
VALUES (@issue_id, @uploader_id, @blob_sha256, @name, @now)
RETURNING *;

-- name: GetAttachment :one
-- No row when the attachment's issue is in a project the viewer cannot see;
-- a pending upload (no issue) is returned to anyone.
SELECT sqlc.embed(attachments), b.size, b.content_type
FROM attachments JOIN blobs b ON b.sha256 = attachments.blob_sha256
LEFT JOIN issues i ON i.id = attachments.issue_id
LEFT JOIN projects p ON p.id = i.project_id
WHERE attachments.id = @id
  AND (attachments.issue_id IS NULL OR can_see_project(p.id, p.visibility, @viewer::uuid, @sees_all::bool));

-- name: GetAttachmentForUpdate :one
SELECT * FROM attachments WHERE id = $1 FOR UPDATE;

-- name: ListIssueAttachments :many
-- Issues of projects the viewer cannot see have none.
SELECT sqlc.embed(attachments), b.size, b.content_type
FROM attachments JOIN blobs b ON b.sha256 = attachments.blob_sha256
JOIN issues i ON i.id = attachments.issue_id
WHERE attachments.issue_id = ANY(@issue_ids::uuid[])
  AND i.project_id IN (SELECT * FROM visible_project_ids(@viewer::uuid, @sees_all::bool))
ORDER BY attachments.created_at, attachments.id;

-- name: AttachmentsUsedInText :many
-- Whether the issue's description or one of its comments links to the
-- attachment as IDsInMarkdown does (same pattern as urlIDRe in
-- internal/domain/attachment/link.go): path case-sensitive, id in any case.
-- The linked ids are extracted once per issue, not once per attachment.
WITH texts AS (
  SELECT i.id AS issue_id, i.description AS body FROM issues i WHERE i.id = ANY(@issue_ids::uuid[])
  UNION ALL
  SELECT c.issue_id, c.body FROM comments c WHERE c.issue_id = ANY(@issue_ids::uuid[])
), linked AS MATERIALIZED (
  SELECT DISTINCT t.issue_id, lower(m[1]) AS id
  FROM texts t,
    regexp_matches(t.body, '/api/attachments/([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})/', 'g') AS m
)
SELECT a.id, (l.id IS NOT NULL)::boolean AS used
FROM attachments a LEFT JOIN linked l ON l.issue_id = a.issue_id AND l.id = a.id::text
WHERE a.issue_id = ANY(@issue_ids::uuid[]);

-- name: DeleteAttachment :exec
DELETE FROM attachments WHERE id = $1;

-- name: LinkPendingAttachments :many
-- Only the actor's own pending uploads; anything else stays untouched.
UPDATE attachments a SET issue_id = @issue_id
FROM blobs b
WHERE b.sha256 = a.blob_sha256 AND a.id = ANY(@ids::uuid[]) AND a.issue_id IS NULL AND a.uploader_id = @uploader_id
RETURNING a.id, a.name, b.size;

-- name: DeleteOldPendingAttachments :many
DELETE FROM attachments WHERE issue_id IS NULL AND created_at < @before RETURNING id;

-- name: UnreferencedBlobs :many
SELECT b.sha256 FROM blobs b
WHERE b.created_at < @before AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.blob_sha256 = b.sha256);

-- name: LockBlobHash :exec
-- Transaction-level advisory lock on a blob hash, shared by every process
-- that writes or removes blob rows and stored files.
SELECT pg_advisory_xact_lock(@space::int, @key::int);

-- name: DeleteBlobIfUnreferenced :execrows
DELETE FROM blobs b WHERE b.sha256 = @sha256
  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.blob_sha256 = b.sha256);

-- name: DeleteOrphanAttachmentAudit :execrows
-- Events without a project of attachments that are gone: written for pending
-- uploads by earlier versions; a project delete misses those of uploads that
-- were never linked.
DELETE FROM audit_events e
WHERE e.entity_type = 'attachment' AND e.project_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.id = e.entity_id);
