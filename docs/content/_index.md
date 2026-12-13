---
title: HonuDB Documentation
cascade:
  type: docs
---

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD033 -->

<p style="display: flex; flex-wrap: wrap; gap: 0.5rem;">
  <a href="https://github.com/rotationalio/honu/actions/workflows/tests.yaml"><img src="https://github.com/rotationalio/honu/actions/workflows/tests.yaml/badge.svg" alt="Build Status" style="margin: 0;" /></a>
  <a href="https://github.com/rotationalio/honu/releases/latest"><img src="https://img.shields.io/github/v/release/rotationalio/honu" alt="GitHub Release" style="margin: 0;" /></a>
  <a href="https://github.com/rotationalio/honu/graphs/contributors"><img src="https://img.shields.io/github/contributors/rotationalio/honu" alt="GitHub Contributors" style="margin: 0;" /></a>
  <a href="https://github.com/rotationalio/honu/blob/main/LICENSE"><img src="https://img.shields.io/github/license/rotationalio/honu" alt="License: BSD3" style="margin: 0;" /></a>
</p>

<!-- markdownlint-restore -->

The HonuDB Database is the first AI native distributed database intended for an audience of AI developers who need to manage multi-modal datasets with snapshots that can map to models and model training. A replicated document database, HonuDB provides rapid data ingestion and collection management for different mimetypes including JSON, Parquet, images, video, and more. With privacy in mind from the start, HonuDB has data governance features such as provenance and lineage tracking (including by geographic location), and fine-grain access controls. Data scientists and machine learning engineers can rely on Honu to manage small to extremely large datasets replicated over multiple geographic areas.

<div class="hx:mt-6 hx:mb-6">
{{< hextra/hero-button text="Get Started Now!" link="quickstart/" >}}
</div>

## Feature overview

{{< cards cols="3" >}}
  {{< card title="Collections & Datasets" subtitle="Collections allow you to manage related data together; Datasets are snapshots of collections that indicate exactly what data was used to train a model." >}}
  {{< card title="Full Versioning" subtitle="All objects in the database are fully versioned to prevent an update from changing the view of a dataset from a model perspective." >}}
  {{< card title="Provenance Awareness" subtitle="Regions and unique writers are tracked across all updates so you can monitor how data is changing in your system and implement privacy controls." >}}
  {{< card title="Smart Replication" subtitle="Honu uses reinforcement learning anti-entropy to maximize consistency and scale replication to hundreds of nodes without increasing your cloud costs." >}}
  {{< card title="Fine-Grain Access Control" subtitle="Collections, objects, and datasets have a hierarchical permission model specifically for AI workloads including training and inferencing permissions." >}}
  {{< card title="Model Context Protocol" subtitle="Honu supports the Model Context Protocol so that you can directly add data to your LLM contexts using semantic similarity indexes." >}}
{{< /cards >}}
