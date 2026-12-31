-- Phase 7: live streaming of ordered run events.
-- Events streamed by the agent while a run is in progress carry their logical
-- position in the run trace so finalize can persist only the missing tail
-- without duplicating already-visible events.

ALTER TABLE agent_events
    ADD COLUMN run_seq integer;

CREATE UNIQUE INDEX agent_events_run_seq_uidx ON agent_events(run_id, run_seq);
