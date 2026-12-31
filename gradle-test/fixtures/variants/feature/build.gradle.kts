plugins {
    id("com.android.dynamic-feature")
}

android {
    namespace = "com.example.feature"
    compileSdk = 36
    defaultConfig {
        minSdk = 24
    }
    buildTypes {
        create("qa") {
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

dependencies {
    implementation(project(":app"))
}
