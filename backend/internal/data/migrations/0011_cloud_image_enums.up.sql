-- 004-ubuntu-cloud-image: enum additions, in their own migration because a
-- value added with ALTER TYPE ... ADD VALUE cannot be used in the same
-- transaction (0012 and the application use them).
ALTER TYPE os_family ADD VALUE IF NOT EXISTS 'ubuntu_cloud';
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'cloud_image';
ALTER TYPE artifact_kind ADD VALUE IF NOT EXISTS 'support_packages';
ALTER TYPE event_phase ADD VALUE IF NOT EXISTS 'media_prepare';
