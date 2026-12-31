pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

dependencyResolutionManagement {
    repositories {
        google()
        mavenCentral()
    }
}

rootProject.name = "variants-fixture"

include(":app", ":e2e", ":feature", ":inner", ":lib", ":testing", ":unused", ":withQa")
