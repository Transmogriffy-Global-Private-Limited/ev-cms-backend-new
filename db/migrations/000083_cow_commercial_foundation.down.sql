-- Safe only when the foundation contains absolutely no commercial rows or
-- event history. Does not modify pre-existing plans/subscriptions/CoW grants.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM cow_plan_addon_offerings) OR
       EXISTS (SELECT 1 FROM cow_plan_addon_offering_events) OR
       EXISTS (SELECT 1 FROM cow_subscription_addon_proposals) OR
       EXISTS (SELECT 1 FROM cow_subscription_addon_proposal_events) THEN
        RAISE EXCEPTION 'refuse CoW C1 rollback: commercial proposal or event data exists';
    END IF;
END;
$$;
DROP TABLE cow_subscription_addon_proposal_events;
DROP TABLE cow_subscription_addon_proposals;
DROP TABLE cow_plan_addon_offering_events;
DROP TABLE cow_plan_addon_offerings;
DROP FUNCTION cow_addon_event_immutability();
DROP FUNCTION cow_subscription_proposal_write_guard();
DROP FUNCTION cow_plan_offering_write_guard();
