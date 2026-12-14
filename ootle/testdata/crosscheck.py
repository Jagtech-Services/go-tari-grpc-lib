"""Independent cross-check of the vectors the ootle package tests use.

Run from the repository root (standard library only, no Go involved):

    python3 -I ootle/testdata/crosscheck.py

It exits non-zero if any check fails.

Bech32m: the BIP-350 reference algorithm (polymod constant 0x2bc830a3),
written from the BIP, not from the Go code.
Account component address: hashlib.blake2b(digest_size=32) over the borsh
preimage of tari-ootle's derive_component_address_from_public_key:
u64le(len(tag)) || tag || ACCOUNT_TEMPLATE_ADDRESS (32 zero bytes, no length)
|| u32le(32) || account_key, with tag "com.tari.ootle.engine.v0.ComponentAddress".
"""
import hashlib, struct, sys

CHARSET = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
BECH32M_CONST = 0x2BC830A3

def polymod(values):
    gen = [0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3]
    chk = 1
    for v in values:
        b = chk >> 25
        chk = (chk & 0x1FFFFFF) << 5 ^ v
        for i in range(5):
            chk ^= gen[i] if ((b >> i) & 1) else 0
    return chk

def hrp_expand(hrp):
    return [ord(x) >> 5 for x in hrp] + [0] + [ord(x) & 31 for x in hrp]

def convertbits(data, frombits, tobits, pad):
    acc = 0; bits = 0; ret = []; maxv = (1 << tobits) - 1
    for value in data:
        acc = (acc << frombits) | value
        bits += frombits
        while bits >= tobits:
            bits -= tobits
            ret.append((acc >> bits) & maxv)
    if pad:
        if bits:
            ret.append((acc << (tobits - bits)) & maxv)
    elif bits >= frombits or ((acc << (tobits - bits)) & maxv):
        return None
    return ret

def encode(hrp, payload):
    data = convertbits(payload, 8, 5, True)
    values = hrp_expand(hrp) + data
    mod = polymod(values + [0] * 6) ^ BECH32M_CONST
    checksum = [(mod >> 5 * (5 - i)) & 31 for i in range(6)]
    return hrp + "1" + "".join(CHARSET[d] for d in data + checksum)

def decode(s):
    if s.lower() != s and s.upper() != s:
        return None
    s = s.lower()
    pos = s.rfind("1")
    hrp, data = s[:pos], [CHARSET.find(c) for c in s[pos + 1:]]
    if polymod(hrp_expand(hrp) + data) != BECH32M_CONST:
        return None
    payload = convertbits(data[:-6], 5, 8, False)
    return hrp, bytes(payload) if payload is not None else None

TAG = b"com.tari.ootle.engine.v0.ComponentAddress"

def component(account_key_hex):
    pre = struct.pack("<Q", len(TAG)) + TAG + bytes(32) + struct.pack("<I", 32) + bytes.fromhex(account_key_hex)
    return "component_" + hashlib.blake2b(pre, digest_size=32).hexdigest()

ok = True
def check(name, got, want):
    global ok
    status = "OK " if got == want else "FAIL"
    if got != want: ok = False
    print(f"{status} {name}: {got}")

ACC = "f6f89e316e6ba5f05e5250ddd4a5d3ed39dcd038cf812cc6a154b6ec0951d25f"
VIEW = "06f832c34f9c91611d7e0b3eeb85a39f55e8f20798ae30adebec385e83983746"
keys = bytes.fromhex(ACC + VIEW)
check("esmeralda", encode("otl_esm_", keys), "otl_esm_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sep2qlu")
check("mainnet", encode("otl_", keys), "otl_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3secjh6l")
check("localnet+tag", encode("otl_loc_", keys + bytes.fromhex("00112233445566778899aabbccddeeff")), "otl_loc_17mufuvtwdwjlqhjj2rwaffwna5uae5pce7qje34p2jmwcz236f0sd7pjcd8eeytpr4lqk0htsk3e740g7gre3t3s4h47cwz7swvrw3sqzy3rx3z4vemc3xd2h0xdmmhl0ah4xh")
h, p = decode("otl_loc_1nsy5c5mfn7jgmg5nm3s3m4vr829tgpeehmymkme6k5wszde6wc7zcfwtyyxwn62tqefqyfyjangalt4zrygzwyf8c6c2jtfqyd8dk0gtwcv5x")
check("localnet literal account", p[:32].hex(), "9c094c53699fa48da293dc611dd5833a8ab40739bec9bb6f3ab51d01373a763c")
check("localnet literal view", p[32:].hex(), "2c25cb210ce9e94b0652022492ecd1dfaea21910271127c6b0a92d20234edb3d")
h, p = decode("otl_esm_18ptyr4z8zsqrmwj3hqfyy7r29q6dl629ennm9d245sqc49qyh4amyevtufsueguhjt0x6zncau52nysx6307227knfng2ejfr80r7pslxnqwf")
check("walletd account", p[:32].hex(), "385641d44714003dba51b81242786a2834dfe945cce7b2b555a4018a9404bd7b")
check("walletd view", p[32:].hex(), "b2658be261cca39792de6d0a78ef28a99206d45fe52bd69a6685664919de3f06")
for k, want in [
    ("44f53520926ec81fbd5a387845beb7df85a96a24ece18738bdcfa6a7822a176d", "component_23e5679a3e55e58e32318b94e258b73e72e3164b658f187fe5de833a861e2d45"),
    ("07" * 32, "component_0f987d031de55aee41a7233426059b1c3506408832f3283eb2bdaed15a314021"),
    (ACC, "component_26cf65a80010d961aa64950a5677fd9d3852adcf3618aa7fe171f6dda8b961ae"),
]:
    check("component " + k[:8], component(k), want)
# Values computed here first and then asserted by the Go tests
# (component_test.go and address_test.go), so the Go code is checked against
# this independent implementation.
check("component walletd-0.57.0 account", component("385641d44714003dba51b81242786a2834dfe945cce7b2b555a4018a9404bd7b"),
      "component_066beff582e1f7eebe63968f552d0f63f7643366c1474c34b60ea6165e34f31c")
check("component localnet-literal account", component("9c094c53699fa48da293dc611dd5833a8ab40739bec9bb6f3ab51d01373a763c"),
      "component_0c8dd19afb03632926373d1e7f9b028fd68c9c05e8f3d45ee6344db207646fcf")
tag = b"0d8f7a0e-6f0b-4c53-9d0e-2f1f5f7f1a11"
check("walletd esm + uuid tag", encode("otl_esm_", bytes.fromhex("385641d44714003dba51b81242786a2834dfe945cce7b2b555a4018a9404bd7b" "b2658be261cca39792de6d0a78ef28a99206d45fe52bd69a6685664919de3f06") + tag),
      "otl_esm_18ptyr4z8zsqrmwj3hqfyy7r29q6dl629ennm9d245sqc49qyh4amyevtufsueguhjt0x6zncau52nysx6307227knfng2ejfr80r7p3svsuxvdmpxpjj6dnxxp3z6drrx5ej6wtyxpjj6vnxx9nr2e3hvcckzvf3u7ez5l")
sys.exit(0 if ok else 1)
