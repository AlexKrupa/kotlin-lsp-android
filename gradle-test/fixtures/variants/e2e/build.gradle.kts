plugins {
    id("com.android.test")
}

android {
    namespace = "com.example.e2e"
    compileSdk = 36
    targetProjectPath = ":app"
    defaultConfig {
        minSdk = 24
    }
    buildTypes {
        create("benchmark") {
            matchingFallbacks += "release"
        }
    }
    flavorDimensions += "contentType"
    productFlavors {
        create("demo") {
            dimension = "contentType"
        }
        create("prod") {
            dimension = "contentType"
        }
    }
}

// Like the plugin of the baseline profiles.
androidComponents.beforeVariants { it.enable = it.buildType == "benchmark" }
