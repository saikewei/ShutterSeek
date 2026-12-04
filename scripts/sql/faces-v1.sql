-- Apply manually as postgres. Requires the existing pgvector extension.
BEGIN;

CREATE TABLE IF NOT EXISTS public.face_runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    status text NOT NULL CHECK (status IN ('scanning','clustering','paused','completed','failed')),
    resume_status text,
    model text NOT NULL,
    total integer NOT NULL DEFAULT 0,
    done integer NOT NULL DEFAULT 0,
    detected integer NOT NULL DEFAULT 0,
    scan_seconds double precision NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    error text
);
CREATE UNIQUE INDEX IF NOT EXISTS face_runs_active ON public.face_runs ((true))
    WHERE status IN ('scanning','clustering','paused');
CREATE TABLE IF NOT EXISTS public.face_scan_items (
    run_id bigint NOT NULL REFERENCES public.face_runs ON DELETE CASCADE,
    photo_id bigint NOT NULL REFERENCES public.photos ON DELETE CASCADE,
    error text,
    PRIMARY KEY (run_id, photo_id)
);
CREATE INDEX IF NOT EXISTS face_items_pending ON public.face_scan_items (run_id, photo_id) WHERE error IS NULL;

CREATE INDEX IF NOT EXISTS face_items_failed_photo ON public.face_scan_items (photo_id) WHERE error IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.face_photo_results (
    photo_id bigint PRIMARY KEY REFERENCES public.photos ON DELETE CASCADE,
    source_hash text NOT NULL,
    model text NOT NULL
);
CREATE TABLE IF NOT EXISTS public.photo_faces (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    photo_id bigint NOT NULL REFERENCES public.photos ON DELETE CASCADE,
    source_hash text NOT NULL,
    model text NOT NULL,
    slot integer NOT NULL,
    x real NOT NULL, y real NOT NULL, w real NOT NULL, h real NOT NULL,
    face_pixels real NOT NULL,
    confidence real NOT NULL CHECK (confidence BETWEEN 0 AND 1),
    embedding vector(128) NOT NULL,
    UNIQUE (photo_id, model, source_hash, slot)
);
CREATE INDEX IF NOT EXISTS photo_faces_photo ON public.photo_faces (photo_id);
CREATE TABLE IF NOT EXISTS public.face_groups (
    run_id bigint NOT NULL REFERENCES public.face_runs ON DELETE CASCADE,
    face_id bigint NOT NULL REFERENCES public.photo_faces ON DELETE CASCADE,
    group_id bigint NOT NULL,
    similarity real CHECK (similarity BETWEEN -1 AND 1),
    PRIMARY KEY (run_id, face_id)
);
CREATE INDEX IF NOT EXISTS face_groups_group ON public.face_groups (run_id, group_id, face_id);
CREATE TABLE IF NOT EXISTS public.face_people (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name text NOT NULL,
    cover_face_id bigint REFERENCES public.photo_faces ON DELETE SET NULL
);
CREATE TABLE IF NOT EXISTS public.face_reviews (
    face_id bigint NOT NULL REFERENCES public.photo_faces ON DELETE CASCADE,
    person_id bigint NOT NULL REFERENCES public.face_people ON DELETE CASCADE,
    decision text NOT NULL CHECK (decision IN ('confirmed','excluded')),
    PRIMARY KEY (face_id, person_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS face_reviews_one_person ON public.face_reviews (face_id) WHERE decision = 'confirmed';
CREATE INDEX IF NOT EXISTS face_reviews_person ON public.face_reviews (person_id, face_id) WHERE decision = 'confirmed';
CREATE TABLE IF NOT EXISTS public.face_ignored (
    face_id bigint PRIMARY KEY REFERENCES public.photo_faces ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS public.face_review_edits (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    actor_id bigint NOT NULL,
    snapshot jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    undone boolean NOT NULL DEFAULT false
);

CREATE OR REPLACE VIEW public.face_public_photos AS
SELECT p.id, p.file_hash, p.taken_at
FROM public.photos p
WHERE EXISTS (
    SELECT 1 FROM public.album_photos ap JOIN public.albums a ON a.id = ap.album_id
    WHERE ap.photo_id = p.id AND a.is_public
);

GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.face_runs, public.face_scan_items,
    public.face_photo_results, public.photo_faces, public.face_groups, public.face_people,
    public.face_reviews, public.face_ignored, public.face_review_edits TO photo_user;
GRANT SELECT ON public.face_public_photos TO photo_user;
GRANT USAGE, SELECT ON SEQUENCE public.face_runs_id_seq, public.photo_faces_id_seq,
    public.face_people_id_seq, public.face_review_edits_id_seq TO photo_user;
COMMIT;
