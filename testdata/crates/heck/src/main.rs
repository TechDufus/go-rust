use heck::{
    AsKebabCase, AsLowerCamelCase, AsShoutySnakeCase, AsSnakeCase, AsTitleCase, AsUpperCamelCase, ToKebabCase,
    ToLowerCamelCase, ToShoutyKebabCase, ToShoutySnakeCase, ToSnakeCase, ToSnekCase, ToTitleCase, ToTrainCase,
    ToUpperCamelCase,
};

fn main() {
    let inputs = [
        "CamelCase",
        "This is Human case.",
        "MixedUP CamelCase, with some Spaces",
        "mixed_up_ snake_case with some _spaces",
        "kebab-case",
        "SHOUTY_SNAKE_CASE",
        "snake_case",
        "XMLHttpRequest",
        "ABC123def",
        "  leading and trailing  ",
        "ünïcödé Straße",
        "",
    ];
    for s in inputs {
        println!("[{}]", s);
        println!("  snake  {}", s.to_snake_case());
        println!("  snek   {}", s.to_snek_case());
        println!("  kebab  {}", s.to_kebab_case());
        println!("  SHOUTY {}", s.to_shouty_snake_case());
        println!("  SHKEB  {}", s.to_shouty_kebab_case());
        println!("  Upper  {}", s.to_upper_camel_case());
        println!("  lower  {}", s.to_lower_camel_case());
        println!("  Title  {}", s.to_title_case());
        println!("  Train  {}", s.to_train_case());
    }
    println!("{}", AsSnakeCase("HelloWorld"));
    println!("{}", AsKebabCase("HelloWorld"));
    println!("{}", AsShoutySnakeCase("HelloWorld"));
    println!("{}", AsUpperCamelCase("hello_world"));
    println!("{}", AsLowerCamelCase("hello_world"));
    println!("{}", AsTitleCase("hello_world"));
    println!("{:>20}|", AsSnakeCase("PaddedValue").to_string());
}
