dependencyResolutionManagement {
    repositories {
        maven("https://repo.acme.test/releases")
        maven(url = uri("https://repo.acme.test/plugins")) {
            name = "plugins"
        }
    }
}
