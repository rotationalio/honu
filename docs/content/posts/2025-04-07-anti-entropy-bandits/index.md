---
title: "Anti-Entropy Bandits: The Research Behind Honu Replication"
type: blog
date: 2025-04-07
tags:
  - Research
  - Informational
---

Honu replicates data with anti-entropy, and its approach comes from a paper presented at the 38th IEEE International Conference on Distributed Computing Systems (ICDCS) in 2018: [Anti-Entropy Bandits for Geo-Replicated Consistency](https://ieeexplore.ieee.org/document/8416408), by Benjamin Bengfort, Konstantinos Xirogiannopoulos, and Pete Keleher of the University of Maryland. The paper shows that replicas can learn which peers to synchronize with, and that doing so makes writes replicate across the world faster. This post walks through the problem, the idea, and the results.

<!--more-->

![Synchronization topologies that emerged between 45 replicas when peers were chosen by an annealing epsilon greedy bandit (left) and an epsilon greedy bandit with ε = 0.1 (right).](topologies.jpg "Synchronization topologies learned by an annealing epsilon greedy bandit (left) and an epsilon greedy bandit with ε = 0.1 (right), from the conference poster")

## The problem: stale reads in a geo-replicated store

In a highly available distributed store, every replica answers clients from its own local copy of the data. A write changes one replica's copy, and until the change reaches the others, their copies have drifted from the global state. The paper calls that drift entropy.

Anti-entropy repairs the drift. Periodically, each replica picks a peer, and the two compare the versions of their objects and keep the most recent version of each. With no new writes, repeated anti-entropy sessions guarantee that every replica ends up with the same data: the system is eventually consistent.

While writes are still arriving, though, a client can read from a replica that has not received the latest version yet: a stale read. Concurrent writes to the same object on replicas that have not yet seen each other's updates cause a second kind of inconsistency, a forked write, and only one of the two writes survives. Both inconsistencies come from visibility latency, the time it takes for a write to reach every replica. To make the system more consistent, the paper sets out to reduce visibility latency.

## Bilateral anti-entropy

The paper uses bilateral anti-entropy, in which a single session both pulls and pushes:

1. The initiating replica sends the remote peer the latest version of every object it stores.
2. The remote peer compares those versions with its own, sends back any objects for which it has a later version, and requests the objects for which the initiator has a later version.
3. The initiator updates its state and sends the requested objects, and the remote peer updates its state.

After one session, both replicas are synchronized with each other, so in the common case each replica synchronizes with two other replicas in every anti-entropy period, rather than one.

With the best possible choice of peers, a write would reach all n replicas in about t log₃ n, where t is the interval between sessions. In practice, replicas often pick a peer that already has the write, and that noise, which grows with the size of the network, keeps real systems well above that bound.

## Why uniform random selection is not enough

The usual way to pick a peer is uniform random selection: every peer is equally likely. It is simple, ensures that every update eventually reaches every online replica, and tolerates failures: an unresponsive replica or a network partition does not block synchronization, and replication resumes without reconfiguration once the failure is repaired. Its weakness is noise. Often a replica picks a peer that has nothing new to exchange, the session is wasted, and every wasted session adds to visibility latency.

A fixed topology of synchronization partners would avoid wasted sessions, but it is fragile: it cannot adapt when access patterns change or a replica fails. The paper looks for a way to keep the robustness of random selection while removing much of the noise.

## The idea: peer selection as a multi-armed bandit

A multi-armed bandit is a classic reinforcement learning problem: a gambler facing a row of slot machines has to decide which arms to pull to win the most, without knowing in advance which machines pay best. In the paper, each remote peer is an arm. After each anti-entropy session, a replica observes how useful the session was and updates its estimate of that peer's payout, so that over time it prefers the peers most likely to have something to exchange.

Usefulness is measured with a reward function. For each phase of a session, the reward is the sum of the conditions that hold, up to 1.0 in total:

| Condition                            | Pull | Push | Total |
| ------------------------------------ | ---: | ---: | ----: |
| Synchronize at least one object      | 0.25 | 0.25 |  0.50 |
| Additional for multiple objects      | 0.05 | 0.05 |  0.10 |
| Latency of 5 ms or less (local)      | 0.10 | 0.10 |  0.20 |
| Latency of 100 ms or less (regional) | 0.10 | 0.10 |  0.20 |
| **Total**                            | 0.50 | 0.50 |  1.00 |

For example, a session with a peer on the same continent that pulls three objects in 50 ms and pushes one object in 50 ms earns 0.40 for the pull (0.25 + 0.05 + 0.10) and 0.35 for the push (0.25 + 0.10), for a total of 0.75. The same exchange with a peer 250 ms away earns no latency rewards, only 0.55. The reward favors peers where writes are happening, and peers that are geographically close.

A bandit has to balance exploiting the peers that have paid off so far with exploring other peers that might be better. The paper compares two simple strategies:

- **Epsilon greedy** selects the peer with the best reward with probability 1 − ε, and otherwise selects any peer uniformly at random. The smaller ε is, the more the bandit exploits known good peers; with ε = 1, it is uniform random selection.
- **Annealing epsilon greedy** starts with a large ε and decreases it on a logarithmic scale as the number of sessions grows, exploring heavily at first and exploiting more as it learns.

Because selection stays probabilistic, every peer can still be chosen, so the system keeps the fault tolerance of random selection.

## The experiment

The authors built a key/value store called Honu, written in Go with gRPC and protocol buffers. Every object was fully replicated across 45 replicas in 15 AWS regions on 5 continents, running on t2.micro instances. Fifteen clients, one per region and each next to one of the replicas, continuously wrote random keys at an average of 5,620.4 puts per second per client. Each region wrote to its own keys, so conflicts could only happen within a region. Synchronization latency between regions ranged from 35 ms to 630 ms.

Each experiment ran for 11 minutes. The bandits learned for 4 minutes with a one-second anti-entropy interval, and then visibility latency was measured for 6 minutes with a 125 ms interval. The paper compares uniform random selection with epsilon greedy bandits at ε = 0.1, 0.2, and 0.5, and with an annealing epsilon greedy bandit.

## Results

**Rewards.** With uniform random selection, the total system reward levels off at about 27. Every bandit strategy eventually earns more, about 125% of the baseline, and with less variation over time. None of the bandits earns high rewards immediately, because they explore first. A small ε can lock onto the wrong peers, a large ε takes longer to find a good topology, and with this static workload the more aggressive strategies reached the best reward fastest. The paper is candid that the gain in reward, while clear, is modest, and that the reward function needs more study.

**Visibility latency.** With the bandits, the average time for a write to become fully visible dropped from 2,360 ms to 1,870 ms, a 490 ms improvement. At the 125 ms interval, that is about four fewer anti-entropy sessions for each write.

**Emerging topologies.** Under uniform selection, the network of synchronizations is a hairball of edges. Under the bandits, clear structure emerges, as the image at the top of this post shows. Most replicas have one or two strong incoming edges, so the improvement does not come from one or two replicas becoming central hubs. Replicas in Canada, Virginia, Sydney, California, and Frankfurt preferred local peers, some replicas in Brazil and India became hubs for cross-region synchronization, and strong regional links formed, such as between California and Ohio. The bandits also showed an isolating effect: Sydney had no significant synchronization partners outside its region.

## Limitations and future work

The paper describes itself as early-stage work. The workload was static, and real workloads change. Epsilon greedy can be slow to adapt to change, because it prefers to exploit peers that have paid off before. The authors suggest penalties in the reward function, rewards scaled by the number of updates exchanged, multi-stage bandits for local, regional, and global peers, and other strategies such as upper confidence bounds, softmax, Bayesian selection, and contextual bandits.

## From the paper to HonuDB

The research store in the paper was the first Honu, and HonuDB carries its name forward. HonuDB's replication is designed around the same approach: bilateral anti-entropy between peers, guided by bandits that learn which peers are worth synchronizing with. The paper's results show why that matters for a database replicated around the world: a store can become more consistent, and waste fewer synchronizations, without giving up the robustness of gossip-based replication.

You can read the paper at [IEEE Xplore](https://ieeexplore.ieee.org/document/8416408) and download [the poster from the conference](anti-entropy-bandits-poster.pdf) (PDF, 3.5 MB). Our follow-up paper, [Bilateral Anti-Entropy for Eventual Consistency](https://dl.acm.org/doi/10.1145/3517209.3524083), describes running bilateral anti-entropy in production for the TRISA Global Directory Service.
