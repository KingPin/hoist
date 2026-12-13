# Rolling updates and Compose replicas

**Hoist currently updates a whole Compose service at once.** A service with two replicas can have zero ready replicas while it is being recreated. Hoist refuses a requested `com.sumguy.hoist.strategy=rolling` before deployment. Do not rely on `max_unavailable` for availability.

## Feasibility assessment

Hoist discovers all running replicas in a project, verifies their identities against Compose, then passes one image override and the desired scale to `docker compose up`. That command gives Hoist no checkpoint between replacing individual replicas. A post-deployment health check finds failures after the change. It cannot enforce an availability budget during recreation.

| Approach | Limitation |
| --- | --- |
| Set `--parallel 1` | Serializes Hoist jobs. Compose still manages every replica in a service together. |
| Use `--only` for one replica | The service image applies to its siblings. Hoist refuses partial replica selections. |
| Start an extra container first | Host ports, singleton workloads, mounted data and network aliases can conflict. An extra container may never receive traffic. |
| Replace individual containers directly | Bypassing Compose risks divergent configuration, replica identities and ownership on the next reconciliation. |
| Use separate projects behind a load balancer | Requires explicit routing, capacity and application-specific readiness and drain semantics. |

For workloads requiring uninterrupted availability, use a controller with rolling deployment support or independently deployable services behind a readiness-aware load balancer. Keep those services out of automatic Hoist recreation until the routing and recovery procedure has been rehearsed. Updating an image cannot undo a data migration.

## Conditions for reconsideration

An isolated test would need to exercise multiple replicas under continuous client traffic, including a slow start, a permanently unhealthy replacement, a killed worker and failed recovery. Throughout each run, measure ready endpoints and successful requests independently of Hoist. Verify the agreed availability budget, stable project ownership, volumes, network identity, scale, image IDs and an ordinary subsequent Compose reconciliation. The existing [deployment test](../tests/integration/deploy_test.go) checks identity and recovery after recreation. It does not measure uninterrupted availability.
