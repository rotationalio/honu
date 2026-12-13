---
title: HonuDB Documentation
layout: hextra-home
cascade:
  type: docs
---

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD033 -->

{{< hextra/hero-badge link="https://github.com/rotationalio/honu/releases" >}}
  <span class="honu-hero-dot"></span>
  <span>Alpha · Open Source</span>
  {{< icon name="arrow-circle-right" attributes="height=14" >}}
{{< /hextra/hero-badge >}}

<div class="hx:mt-6 hx:mb-6 honu-hero-headline">
{{< hextra/hero-headline >}}
  The AI native&nbsp;<br class="hx:sm:block hx:hidden" />distributed database
{{< /hextra/hero-headline >}}
</div>

<div class="hx:mb-12">
{{< hextra/hero-subtitle >}}
  Versioned, replicated datasets for model training and inferencing,&nbsp;<br class="hx:sm:block hx:hidden" />from a single node to hundreds across the globe.
{{< /hextra/hero-subtitle >}}
</div>

<div class="hx:mb-6">
{{< hextra/hero-button text="Get Started Now!" link="quickstart/" >}}
</div>

<div class="hx:mt-6 hx:mb-6">

The HonuDB Database is the first AI native distributed database intended for an audience of AI developers who need to manage multi-modal datasets with snapshots that can map to models and model training. A replicated document database, HonuDB provides rapid data ingestion and collection management for different mimetypes including JSON, Parquet, images, video, and more. With privacy in mind from the start, HonuDB has data governance features such as provenance and lineage tracking (including by geographic location), and fine-grain access controls. Data scientists and machine learning engineers can rely on Honu to manage small to extremely large datasets replicated over multiple geographic areas.

</div>

<p class="honu-badges hx:mb-12">
  <a href="https://github.com/rotationalio/honu/actions/workflows/tests.yaml"><img src="https://github.com/rotationalio/honu/actions/workflows/tests.yaml/badge.svg" alt="Build Status" /></a>
  <a href="https://github.com/rotationalio/honu/releases/latest"><img src="https://img.shields.io/github/v/release/rotationalio/honu" alt="GitHub Release" /></a>
  <a href="https://github.com/rotationalio/honu/graphs/contributors"><img src="https://img.shields.io/github/contributors/rotationalio/honu" alt="GitHub Contributors" /></a>
  <a href="https://github.com/rotationalio/honu/blob/main/LICENSE"><img src="https://img.shields.io/github/license/rotationalio/honu" alt="License: BSD3" /></a>
</p>

<!-- markdownlint-restore -->

{{< hextra/feature-grid >}}
  {{< hextra/feature-card
    title="Collections & Datasets"
    subtitle="Collections allow you to manage related data together; Datasets are snapshots of collections that indicate exactly what data was used to train a model."
    class="honu-feature-green"
  >}}
  {{< hextra/feature-card
    title="Full Versioning"
    subtitle="All objects in the database are fully versioned to prevent an update from changing the view of a dataset from a model perspective."
    class="honu-feature-blue"
  >}}
  {{< hextra/feature-card
    title="Provenance Awareness"
    subtitle="Regions and unique writers are tracked across all updates so you can monitor how data is changing in your system and implement privacy controls."
    class="honu-feature-green"
  >}}
  {{< hextra/feature-card
    title="Smart Replication"
    subtitle="Honu uses reinforcement learning anti-entropy to maximize consistency and scale replication to hundreds of nodes without increasing your cloud costs."
    class="honu-feature-blue"
  >}}
  {{< hextra/feature-card
    title="Fine-Grain Access Control"
    subtitle="Collections, objects, and datasets have a hierarchical permission model specifically for AI workloads including training and inferencing permissions."
    class="honu-feature-green"
  >}}
  {{< hextra/feature-card
    title="Model Context Protocol"
    subtitle="Honu supports the Model Context Protocol so that you can directly add data to your LLM contexts using semantic similarity indexes."
    class="honu-feature-blue"
  >}}
{{< /hextra/feature-grid >}}
