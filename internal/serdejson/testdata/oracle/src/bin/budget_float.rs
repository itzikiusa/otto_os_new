//! Pure standard-library formatting/IEEE fixture; no application or profile.
use serde_json::json;
fn main() {
    let values = [
        ("1.005", 1.005), ("2.675", 2.675), ("0.125", 0.125),
        ("0.375", 0.375), ("negative-zero", -0.0), ("negative-half-cent", -0.005),
        ("maximum", f64::MAX), ("1e20", 1e20), ("1e-8", 1e-8),
        ("positive-infinity", f64::INFINITY), ("negative-infinity", f64::NEG_INFINITY),
        ("nan", f64::NAN), ("79-percent", 79.0 / 100.0),
        ("80-percent", 80.0 / 100.0), ("100-percent", 100.0 / 100.0),
        ("below-80", f64::from_bits(0.8f64.to_bits()-1)),
        ("above-80", f64::from_bits(0.8f64.to_bits()+1)),
        ("below-100", f64::from_bits(1.0f64.to_bits()-1)),
        ("above-100", f64::from_bits(1.0f64.to_bits()+1)),
    ];
    for (id, value) in values {
        println!("{}", json!({"id":id,"bits":value.to_bits().to_string(),
            "fixed_two":format!("{value:.2}"),"warning":value >= 0.8,"exceeded":value >= 1.0}));
    }
}
