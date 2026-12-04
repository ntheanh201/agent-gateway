-- ARD: an Agent owner may list their Agent in the public catalog.

ALTER TABLE public.agents ADD COLUMN discoverable boolean NOT NULL DEFAULT false;
