plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.app"
    compileSdk = 36
    dynamicFeatures += ":feature"
    defaultConfig {
        minSdk = 24
    }
    buildTypes {
        create("qa") {
            isDefault = true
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
            isDefault = true
        }
    }
}

dependencies {
    implementation(project(":lib"))
    implementation(project(":withQa"))
}
