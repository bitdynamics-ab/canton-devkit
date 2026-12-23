val devkitProtocolVersion =
  sys.env.get("CANTON_PROTOCOL_VERSION").filter(_.nonEmpty).fold[ProtocolVersion](ProtocolVersion.v37)(ProtocolVersion.tryCreate)

val devkitParticipants = Seq(`trader`, `issuer`)

utils.retry_until_true {
  devkitParticipants.forall { participant =>
    participant.health.initialized() &&
      participant.synchronizers.list_connected().exists(_.synchronizerAlias.unwrap == "global")
  }
}

bootstrap.synchronizer(
  synchronizerName = "private",
  sequencers = Seq(`private-sequencer`),
  mediators = Seq(`private-mediator`),
  synchronizerOwners = Seq(`private-sequencer`),
  synchronizerThreshold = 1,
  staticSynchronizerParameters = StaticSynchronizerParameters.defaultsWithoutKMS(devkitProtocolVersion),
)

`trader`.synchronizers.connect_local(`private-sequencer`, "private")
if (`trader`.synchronizers.config("private").exists(_.priority != 1)) {
  `trader`.synchronizers.modify("private", _.copy(priority = 1))
}

`issuer`.synchronizers.connect_local(`private-sequencer`, "private")
if (`issuer`.synchronizers.config("private").exists(_.priority != 0)) {
  `issuer`.synchronizers.modify("private", _.copy(priority = 0))
}

utils.retry_until_true {
  `trader`.synchronizers.active("private") &&
  `issuer`.synchronizers.active("private")
}

utils.retry_until_true {
  Set("global", "private").subsetOf(`trader`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet) &&
  Set("global", "private").subsetOf(`issuer`.synchronizers.list_connected().map(_.synchronizerAlias.unwrap).toSet)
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
