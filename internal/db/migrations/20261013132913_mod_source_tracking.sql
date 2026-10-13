-- Add mod source tracking columns to table: "mods"
ALTER TABLE `mods` ADD COLUMN `mod_source` integer NOT NULL DEFAULT 1;
-- Add column "source_project_id" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_project_id` text NULL;
-- Add column "source_version_id" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_version_id` text NULL;
-- Add column "source_slug" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_slug` text NULL;
-- Add column "source_url" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_url` text NULL;
-- Add column "source_hash" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_hash` text NULL;
-- Add column "source_hash_algo" to table: "mods"
ALTER TABLE `mods` ADD COLUMN `source_hash_algo` text NULL;
