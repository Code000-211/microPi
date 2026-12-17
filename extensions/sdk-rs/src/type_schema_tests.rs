use crate::{BigInt, TValue, Type};
use serde_json::json;

/// Pi's value holds a bigint (`Type.Literal(1n)`, a `Type.Script("1n")` result); `JSON.stringify` of it throws "Do not know how to serialize a BigInt".
#[test]
fn a_schema_holds_a_bigint_and_only_writing_it_as_json_fails() {
    let literal = Type::literal(
        BigInt::parse("123456789012345678901234567890").unwrap(),
        None,
    )
    .unwrap();
    assert!(
        Type::is_literal(&literal) && literal.get("type") == Some(&TValue::Json(json!("bigint")))
    );
    assert_eq!(
        literal.get("const"),
        Some(&TValue::BigInt(
            BigInt::parse("0123456789012345678901234567890").unwrap()
        ))
    );
    assert_eq!(BigInt::parse("-0").unwrap().digits(), "0");
    assert!(
        BigInt::parse("1.5").is_err() && BigInt::parse("").is_err() && BigInt::parse("-").is_err()
    );
    assert_eq!(
        literal.try_to_json(),
        Err("Do not know how to serialize a BigInt".to_string())
    );
    let nested = Type::object(
        vec![("a".to_string(), TValue::Schema(literal.clone()))],
        None,
    );
    assert_eq!(
        nested.try_to_json(),
        Err(crate::type_schema::BIGINT_STRINGIFY_ERROR.to_string())
    );
    assert_eq!(
        nested.try_to_value(),
        Err(crate::type_schema::BIGINT_STRINGIFY_ERROR.to_string())
    );
    assert_eq!(
        serde_json::to_string(&nested).unwrap_err().to_string(),
        "Do not know how to serialize a BigInt"
    );
    assert!(std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| nested.to_json())).is_err());
    // The wire carries it as Pi writes it and reads back as the same schema.
    let wire = crate::type_engine::encode_wire(&TValue::Schema(literal.clone()));
    assert_eq!(
        wire["e"]["const"],
        json!({"\u{0}": "n", "v": "123456789012345678901234567890"})
    );
    assert_eq!(
        crate::type_engine::decode_wire(&wire, &[]).unwrap(),
        TValue::Schema(literal)
    );
}

/// Time of `Type::pick` through a host (the socket PIG_EXT_SOCKET names); run by TestTypePickRoundTripReport: `cargo test --lib engine_pick_round_trip -- --ignored --nocapture`.
#[test]
#[ignore]
fn engine_pick_round_trip() {
    let s = Type::string(None);
    let base = Type::object(
        vec![
            ("id".to_string(), TValue::Schema(s.clone())),
            ("name".to_string(), TValue::Schema(Type::optional(&s))),
            ("n".to_string(), TValue::Schema(Type::integer(None))),
            (
                "tags".to_string(),
                TValue::Schema(Type::array(s.clone(), None)),
            ),
        ],
        None,
    );
    for _ in 0..200 {
        Type::pick(base.clone(), ["id", "name"], None).unwrap();
    }
    let n = 5000;
    let start = std::time::Instant::now();
    for _ in 0..n {
        Type::pick(base.clone(), ["id", "name"], None).unwrap();
    }
    println!(
        "US_PER_CALL={:.1}",
        start.elapsed().as_secs_f64() / f64::from(n) * 1e6
    );
}
