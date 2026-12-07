repositories {
    maven { url = uri("https://repo.acme.test/maven2") }
}

publishing {
    repositories {
        maven { url = uri("https://publish.acme.test/releases") }
    }
}
