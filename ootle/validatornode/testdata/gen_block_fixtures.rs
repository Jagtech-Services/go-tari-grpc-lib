//! Prints three storage Blocks of one shard group's chain (genesis <- block1 <-
//! block2), serialized by tari-ootle's own serde, as one JSON object:
//! {"genesis", "block1", "block2"}. Written for go-tari-grpc-lib's validatornode
//! fixtures (list_blocks, get_block, get_blocks), which pass a block through as
//! raw JSON. Values are fixed so the output is deterministic.
//!
//! Run it from a tari-ootle checkout of the release the fixtures mirror:
//!   cp gen_block_fixtures.rs crates/storage/examples/
//!   cargo run -p tari_ootle_storage --example gen_block_fixtures > blocks.json
//! then put the blocks in the answers, keeping their other members:
//! list_blocks.json (block1, genesis: the block named, then the blocks below
//! it in the node's index of its epoch, here its parent as the chain has no
//! forks),
//! get_block.json (block1) and get_blocks.json (block2, block1). Set blockID,
//! genesisBlockID and tipBlockID in ../fake_test.go to their header ids.
//!
//! The stored metadata is what a v0.57 node holds for such a chain: its RocksDB
//! store sets neither block_time nor stored_at (state_store_rocksdb's
//! blocks_insert leaves block_time unset, and nothing sets stored_at), a
//! block's justify_qc_id is the QC its child carries (add_justify_qc in
//! on_ready_to_vote_on_local_block), and three blocks form no 3-chain, so no
//! commit_qc_id is set (update_nodes).
use tari_consensus_types::{Decision, ProposalCertificate, ShardGroupAccumulatedData};
use tari_crypto::{keys::SecretKey as _, tari_utilities::ByteArray};
use tari_engine_types::fees::ExhaustBurnRate;
use tari_ootle_common_types::{Epoch, ExtraData, NodeHeight, ProtocolVersion, ShardGroup};
use tari_ootle_storage::consensus_models::{
    Block,
    BlockCommands,
    Command,
    EndEpochAtom,
    LeaderFee,
    LocalOnlyAtom,
    LockedEpoch,
    MultiShardAtom,
};
use tari_ootle_transaction::{Network, TransactionId};
use tari_sidechain::{
    CompressedPublicKey,
    DecodedValidatorBlockSignature,
    FixedHash,
    PrivateKey,
    ProposalVoteMessage,
    QcSignatures,
    QuorumDecision,
    SignerBitmap,
    ValidatorBlockSignature,
};
use tari_template_lib_types::{
    Hash32,
    crypto::{RistrettoPublicKeyBytes, Scalar32Bytes, SchnorrSignatureBytes},
};

const NETWORK: Network = Network::Esmeralda;
const PROTOCOL: ProtocolVersion = ProtocolVersion::V1;
const EPOCH: Epoch = Epoch(10990);
const COMMITTEE_SIZE: usize = 4;

fn secret(i: u8) -> PrivateKey {
    PrivateKey::from_uniform_bytes(&[i; 64]).unwrap()
}

fn public_key_bytes(i: u8) -> RistrettoPublicKeyBytes {
    let pk = CompressedPublicKey::from_secret_key(&secret(i));
    let arr: [u8; 32] = pk.as_bytes().try_into().unwrap();
    RistrettoPublicKeyBytes::from(arr)
}

fn hash(b: u8) -> FixedHash {
    FixedHash::new([b; 32])
}

/// The leader's signature over a block id, as header bytes.
fn leader_signature(signer: u8, message: &FixedHash) -> SchnorrSignatureBytes {
    let nonce = PrivateKey::from_uniform_bytes(&[signer.wrapping_add(100); 64]).unwrap();
    let sig = DecodedValidatorBlockSignature::sign_with_nonce_and_message(&secret(signer), nonce, message).unwrap();
    let nonce_bytes: [u8; 32] = sig.get_public_nonce().as_bytes().try_into().unwrap();
    SchnorrSignatureBytes::new(
        RistrettoPublicKeyBytes::from(nonce_bytes),
        Scalar32Bytes::from_bytes(sig.get_signature().as_bytes()).unwrap(),
    )
}

/// A proposal certificate for `block`, signed by committee members 1, 2 and 3 of 4.
fn certify(block: &Block) -> ProposalCertificate {
    let block_id = *block.id().hash();
    let message = ProposalVoteMessage::new(
        PROTOCOL as u32,
        &block_id,
        QuorumDecision::Accept,
        block.epoch().as_u64(),
        block.height().as_u64(),
    )
    .calculate_hash();
    let signers = [1u8, 2, 3];
    let signatures = signers
        .iter()
        .map(|&i| {
            let nonce = PrivateKey::from_uniform_bytes(&[i.wrapping_add(50); 64]).unwrap();
            let sig = DecodedValidatorBlockSignature::sign_with_nonce_and_message(&secret(i), nonce, message).unwrap();
            ValidatorBlockSignature::new_from_schnorr(sig)
        })
        .collect();
    ProposalCertificate::new(
        block.header().calculate_hash(),
        *block.parent(),
        block.height(),
        block.epoch(),
        block.shard_group(),
        QcSignatures::Schnorr {
            signers: SignerBitmap::from_indices(COMMITTEE_SIZE, signers.iter().map(|&i| usize::from(i - 1))).unwrap(),
            signatures,
        },
        QuorumDecision::Accept,
    )
}

#[allow(clippy::too_many_arguments)]
fn build(
    parent: &Block,
    height: u64,
    leader: u8,
    commands: Vec<Command>,
    total_leader_fee: u64,
    timestamp: u64,
    state_root: u8,
) -> Block {
    let make = |signature: SchnorrSignatureBytes| {
        Block::create(
            NETWORK,
            PROTOCOL,
            *parent.id(),
            certify(parent),
            None,
            NodeHeight(height),
            EPOCH,
            parent.shard_group(),
            public_key_bytes(leader),
            BlockCommands::init(commands.clone()).unwrap(),
            hash(state_root),
            total_leader_fee,
            signature,
            timestamp,
            hash(0xe0),
            ShardGroupAccumulatedData::default(),
            ExtraData::default(),
        )
        .unwrap()
    };
    // The leader signs the block id, which does not cover the signature.
    let unsigned = make(SchnorrSignatureBytes::zero());
    let signed = make(leader_signature(leader, unsigned.id().hash()));
    assert_eq!(unsigned.id(), signed.id(), "the block id covers the signature");
    signed
}

/// Sets justify_qc_id, the id of the QC that certifies the block (carried by its
/// child), through serde, as a block read back from the node's store has it.
fn justified_by(block: Block, qc: &ProposalCertificate) -> Block {
    let mut v = serde_json::to_value(&block).unwrap();
    v["justify_qc_id"] = serde_json::to_value(Some(qc.calculate_id())).unwrap();
    let out: Block = serde_json::from_value(v).unwrap();
    assert_eq!(out.id(), block.id());
    out
}

fn main() {
    let shard_group = ShardGroup::new(1u32, 128u32);
    let genesis = Block::genesis(
        NETWORK,
        PROTOCOL,
        EPOCH,
        hash(0xe0),
        shard_group,
        hash(0x5a),
        None,
        ExhaustBurnRate::new(1000),
    );

    // A local-only transaction and a cross-shard prepare.
    let block1 = build(
        &genesis,
        1,
        1,
        vec![
            Command::LocalOnly(LocalOnlyAtom {
                id: TransactionId::new([0x11; 32]),
                decision: Decision::Commit,
                transaction_fee: 2500,
                leader_fee: Some(LeaderFee {
                    fee: 2250,
                    exhaust_burn: 250,
                }),
            }),
            Command::LocalPrepare(MultiShardAtom {
                id: TransactionId::new([0x22; 32]),
                decision: Decision::Commit,
                evidence: Default::default(),
                transaction_fee: 4000,
                leader_fee: Some(LeaderFee {
                    fee: 1800,
                    exhaust_burn: 400,
                }),
                fee_intent_only: false,
                locked_epoch: LockedEpoch::new(EPOCH, Hash32::from_array([0x33; 32]), ExhaustBurnRate::new(1000)),
            }),
        ],
        4050,
        1_797_141_600, // 2026-12-13 06:00:00 UTC
        0x5b,
    );
    // The epoch's end.
    let block2 = build(
        &block1,
        2,
        2,
        vec![Command::EndEpoch(EndEpochAtom::new(hash(0x44)))],
        0,
        1_797_141_601,
        0x5b,
    );

    let genesis = justified_by(genesis, block1.justify());
    let block1 = justified_by(block1, block2.justify());

    // Each block is written straight from the Block type, so its members come
    // in declaration order, as the node writes them (serde_json::Value would
    // sort them).
    println!(
        "{{\"genesis\":{},\"block1\":{},\"block2\":{}}}",
        serde_json::to_string(&genesis).unwrap(),
        serde_json::to_string(&block1).unwrap(),
        serde_json::to_string(&block2).unwrap()
    );
}
