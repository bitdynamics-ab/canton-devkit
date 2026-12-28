val devkitProtocolVersion =
  sys.env.get("CANTON_PROTOCOL_VERSION").filter(_.nonEmpty).fold[ProtocolVersion](ProtocolVersion.v37)(ProtocolVersion.tryCreate)

val devkitSynchronizerNodes = Seq(`app-sequencer`, `app-mediator`, `settlement-sequencer`, `settlement-mediator`)

utils.retry_until_true(10.minutes) {
  devkitSynchronizerNodes.forall { node =>
    node.health.is_running() && (node.health.initialized() || node.health.is_ready_for_initialization())
  }
}

val devkitParticipants = Seq(`app-provider`, `app-user`, `trader`, `issuer`)

utils.retry_until_true(10.minutes) {
  devkitParticipants.forall { participant =>
    participant.health.is_running() && participant.health.initialized() &&
      participant.synchronizers.list_connected().exists(_.synchronizerAlias.unwrap == "global")
  }
}

bootstrap.synchronizer(
  synchronizerName = "app-synchronizer",
  sequencers = Seq(`app-sequencer`),
  mediators = Seq(`app-mediator`),
  synchronizerOwners = Seq(`app-sequencer`),
  synchronizerThreshold = 1,
  staticSynchronizerParameters = StaticSynchronizerParameters.defaultsWithoutKMS(devkitProtocolVersion),
)

bootstrap.synchronizer(
  synchronizerName = "settlement",
  sequencers = Seq(`settlement-sequencer`),
  mediators = Seq(`settlement-mediator`),
  synchronizerOwners = Seq(`settlement-sequencer`),
  synchronizerThreshold = 1,
  staticSynchronizerParameters = StaticSynchronizerParameters.defaultsWithoutKMS(devkitProtocolVersion),
)

`app-provider`.synchronizers.connect_local(`app-sequencer`, "app-synchronizer")
if (`app-provider`.synchronizers.config("app-synchronizer").exists(_.priority != 0)) {
  `app-provider`.synchronizers.modify("app-synchronizer", _.copy(priority = 0))
}

`app-user`.synchronizers.connect_local(`app-sequencer`, "app-synchronizer")
if (`app-user`.synchronizers.config("app-synchronizer").exists(_.priority != 0)) {
  `app-user`.synchronizers.modify("app-synchronizer", _.copy(priority = 0))
}

`trader`.synchronizers.connect_local(`settlement-sequencer`, "settlement")
if (`trader`.synchronizers.config("settlement").exists(_.priority != 1)) {
  `trader`.synchronizers.modify("settlement", _.copy(priority = 1))
}

`trader`.synchronizers.connect_local(`app-sequencer`, "app-synchronizer")
if (`trader`.synchronizers.config("app-synchronizer").exists(_.priority != 0)) {
  `trader`.synchronizers.modify("app-synchronizer", _.copy(priority = 0))
}

`issuer`.synchronizers.connect_local(`settlement-sequencer`, "settlement")
if (`issuer`.synchronizers.config("settlement").exists(_.priority != 0)) {
  `issuer`.synchronizers.modify("settlement", _.copy(priority = 0))
}

utils.retry_until_true {
  `app-provider`.synchronizers.active("app-synchronizer") &&
  `app-user`.synchronizers.active("app-synchronizer") &&
  `trader`.synchronizers.active("settlement") &&
  `trader`.synchronizers.active("app-synchronizer") &&
  `issuer`.synchronizers.active("settlement")
}

utils.retry_until_true {
  Set("global", "app-synchronizer").subsetOf(`app-provider`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet) &&
  Set("global", "app-synchronizer").subsetOf(`app-user`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet) &&
  Set("global", "settlement", "app-synchronizer").subsetOf(`trader`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet) &&
  Set("global", "settlement").subsetOf(`issuer`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet)
}

val devkitMultiSyncFlag = SynchronizerTrustCertificate.ParticipantTopologyFeatureFlag.EnableMultiSynchronizer

devkitParticipants.foreach { participant =>
  participant.synchronizers.list_connected().map(_.synchronizerId).distinct.foreach { synchronizerId =>
    val current = participant.topology.synchronizer_trust_certificates
      .list(store = Some(TopologyStoreId.Synchronizer(synchronizerId)), filterUid = participant.id.filterString)
      .flatMap(_.item.featureFlags)
      .distinct
    if (!current.contains(devkitMultiSyncFlag)) {
      participant.topology.synchronizer_trust_certificates
        .propose(participant.id, synchronizerId, featureFlags = current :+ devkitMultiSyncFlag)
    }
  }
}

utils.retry_until_true {
  devkitParticipants.forall { participant =>
    participant.synchronizers.list_connected().map(_.synchronizerId).distinct.forall { synchronizerId =>
      participant.topology.synchronizer_trust_certificates
        .list(store = Some(TopologyStoreId.Synchronizer(synchronizerId)), filterUid = participant.id.filterString)
        .exists(_.item.featureFlags.contains(devkitMultiSyncFlag))
    }
  }
}

println("devkit: dedicated synchronizers ready")
