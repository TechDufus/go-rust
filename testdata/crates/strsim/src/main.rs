use strsim::{
    damerau_levenshtein, generic_hamming, generic_levenshtein, hamming, jaro, jaro_winkler, levenshtein,
    normalized_damerau_levenshtein, normalized_levenshtein, osa_distance, sorensen_dice, StrSimError,
};

fn main() {
    let pairs = [
        ("kitten", "sitting"),
        ("martha", "marhta"),
        ("dixon", "dicksonx"),
        ("ab", "ba"),
        ("", "abc"),
        ("same", "same"),
        ("Saturday", "Sunday"),
        ("français", "francais"),
    ];
    for (a, b) in pairs {
        println!("{} / {}", a, b);
        println!("  lev {} norm {:.4}", levenshtein(a, b), normalized_levenshtein(a, b));
        println!("  osa {} dl {} ndl {:.4}", osa_distance(a, b), damerau_levenshtein(a, b), normalized_damerau_levenshtein(a, b));
        println!("  jaro {:.4} jw {:.4}", jaro(a, b), jaro_winkler(a, b));
        println!("  dice {:.4}", sorensen_dice(a, b));
    }
    println!("{:?}", hamming("karolin", "kathrin"));
    println!("{:?}", hamming("abc", "ab"));
    println!("{}", hamming("abc", "ab") == Err(StrSimError::DifferentLengthArgs));
    println!("{:?}", generic_hamming(&[1, 2, 3, 4], &[1, 0, 3, 0]));
    println!("{}", generic_levenshtein(&vec![1, 2, 3], &vec![0, 2, 3, 4]));
    println!("{}", StrSimError::DifferentLengthArgs);
}
